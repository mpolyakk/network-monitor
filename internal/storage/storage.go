package storage

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"network-monitor/internal/config"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Measurement struct {
	Time       time.Time `json:"timestamp"`
	AgentID    string    `json:"agent_id"`
	Target     string    `json:"target"`
	LatencyMs  float64   `json:"latency_ms"`
	StatusCode int       `json:"status_code"`
	Status     string    `json:"status"`
	Error      string    `json:"error,omitempty"`
}

type Storage struct {
	pool   *pgxpool.Pool
	cfg    *config.CollectorConfig
	logger *slog.Logger
	
	// Канал для асинхронной записи
	ingestCh chan Measurement
	doneCh   chan struct{}
}

func New(ctx context.Context, cfg *config.CollectorConfig, logger *slog.Logger) (*Storage, error) {
	poolCfg, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("failed to parse DSN: %w", err)
	}
	poolCfg.MaxConns = int32(cfg.MaxConnections)
	poolCfg.MinConns = 5

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create pool: %w", err)
	}

	// Проверяем подключение
	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	s := &Storage{
		pool:     pool,
		cfg:      cfg,
		logger:   logger,
		ingestCh: make(chan Measurement, cfg.ResultsBufSize),
		doneCh:   make(chan struct{}),
	}

	// Запускаем фоновый batch writer
	go s.batchWriter(ctx)

	return s, nil
}

// Ingest принимает метрику и кладёт в буфер (не блокируется)
func (s *Storage) Ingest(m Measurement) error {
	select {
	case s.ingestCh <- m:
		return nil
	default:
		// Буфер переполнен — возвращаем ошибку для backpressure
		return fmt.Errorf("ingest buffer full")
	}
}

// batchWriter собирает метрики в пакеты и записывает в БД
func (s *Storage) batchWriter(ctx context.Context) {
	defer close(s.doneCh)
	
	ticker := time.NewTicker(s.cfg.BatchInterval)
	defer ticker.Stop()
	
	batch := make([]Measurement, 0, s.cfg.BatchSize)
	
	flush := func() {
		if len(batch) == 0 {
			return
		}
		
		start := time.Now()
		n, err := s.writeBatch(ctx, batch)
		if err != nil {
			s.logger.Error("failed to write batch", "error", err, "count", len(batch))
		} else {
			s.logger.Debug("batch written", "count", n, "duration", time.Since(start))
		}
		batch = batch[:0]
	}
	
	for {
		select {
		case <-ctx.Done():
			s.logger.Info("batch writer: context cancelled, flushing remaining")
			flush()
			return
			
		case m, ok := <-s.ingestCh:
			if !ok {
				flush()
				return
			}
			batch = append(batch, m)
			
			if len(batch) >= s.cfg.BatchSize {
				flush()
			}
			
		case <-ticker.C:
			flush()
		}
	}
}

// writeBatch использует pgx.CopyFrom для массовой вставки (в 20-50 раз быстрее)
func (s *Storage) writeBatch(ctx context.Context, batch []Measurement) (int, error) {
	rows := make([][]interface{}, 0, len(batch))
	for _, m := range batch {
		rows = append(rows, []interface{}{
			m.Time, m.AgentID, m.Target, m.LatencyMs, m.StatusCode, m.Status, m.Error,
		})
	}

	columns := []string{"time", "agent_id", "target", "latency_ms", "status_code", "status", "error"}
	
	copyCount, err := s.pool.CopyFrom(
		ctx,
		pgx.Identifier{"measurements"},
		columns,
		pgx.CopyFromRows(rows),
	)
	
	return int(copyCount), err
}

// GetLatest возвращает последний статус по каждому сервису (для дашборда)
func (s *Storage) GetLatest(ctx context.Context) ([]Measurement, error) {
	query := `
		SELECT DISTINCT ON (target) 
			time, agent_id, target, latency_ms, status_code, status, error
		FROM measurements
		ORDER BY target, time DESC
	`
	
	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	
	var results []Measurement
	for rows.Next() {
		var m Measurement
		err := rows.Scan(&m.Time, &m.AgentID, &m.Target, &m.LatencyMs, &m.StatusCode, &m.Status, &m.Error)
		if err != nil {
			return nil, err
		}
		results = append(results, m)
	}
	
	return results, rows.Err()
}


// GetHistory возвращает историю для графика
func (s *Storage) GetHistory(ctx context.Context, target string, window, interval time.Duration) ([]Measurement, error) {
	s.logger.Info("GetHistory called", 
		"target", target, 
		"window", window.String())
	
	if s.pool == nil {
		s.logger.Error("Database pool is nil")
		return nil, fmt.Errorf("database not connected")
	}
	
	seconds := int64(window.Seconds())
	
	// Используем конфигируемый лимит
	query := fmt.Sprintf(`
		SELECT time, agent_id, target, latency_ms, 
		       COALESCE(status_code, 0), 
		       status, 
		       COALESCE(error, '')
		FROM measurements
		WHERE target = $1 
		  AND time > NOW() - ($2 * interval '1 second')
		ORDER BY time ASC
		LIMIT %d
	`, s.cfg.HistoryLimit)
	
	s.logger.Debug("Executing GetHistory query", 
		"target", target, 
		"seconds", seconds,
		"limit", s.cfg.HistoryLimit)
	
	rows, err := s.pool.Query(ctx, query, target, seconds)
	if err != nil {
		s.logger.Error("GetHistory query failed", 
			"error", err, 
			"target", target)
		return nil, fmt.Errorf("query error: %w", err)
	}
	defer rows.Close()
	
	var results []Measurement
	
	for rows.Next() {
		var m Measurement
		var statusCode int
		var dbError sql.NullString
		
		err := rows.Scan(
			&m.Time,
			&m.AgentID,
			&m.Target,
			&m.LatencyMs,
			&statusCode,
			&m.Status,
			&dbError,
		)
		if err != nil {
			s.logger.Error("GetHistory scan failed", "error", err)
			return nil, fmt.Errorf("scan error: %w", err)
		}
		
		m.StatusCode = statusCode
		if dbError.Valid {
			m.Error = dbError.String
		} else {
			m.Error = ""
		}
		
		results = append(results, m)
	}
	
	if err = rows.Err(); err != nil {
		return nil, err
	}
	
	s.logger.Info("GetHistory completed", "count", len(results), "target", target)
	return results, nil
}

// RegisterService добавляет сервис в конфигурацию (авто-регистрация от агента)
func (s *Storage) RegisterService(ctx context.Context, target, displayName string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO services (target, display_name) VALUES ($1, $2) ON CONFLICT (target) DO NOTHING`,
		target, displayName,
	)
	return err
}

// Close gracefully закрывает соединение и ожидает завершения batch writer
func (s *Storage) Close(ctx context.Context) error {
	// Закрываем канал — batch writer увидит и завершится
	close(s.ingestCh)
	
	// Ждём завершения writer'а с таймаутом
	select {
	case <-s.doneCh:
		s.logger.Info("batch writer finished")
	case <-time.After(5 * time.Second):
		s.logger.Warn("timeout waiting for batch writer")
	}
	
	s.pool.Close()
	s.logger.Info("storage closed")
	return nil
}