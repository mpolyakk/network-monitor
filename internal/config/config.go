package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/kelseyhightower/envconfig"
)

type AgentConfig struct {
	AgentID         string        `envconfig:"AGENT_ID" default:"agent-1"`
	CollectorURL    string        `envconfig:"COLLECTOR_URL"`
	Targets         []string      `envconfig:"TARGETS" default:"https://httpbin.org/get, https://google.com, https://yandex.ru, https://api.github.com"`
	ProbeInterval   time.Duration `envconfig:"PROBE_INTERVAL" default:"1s"`
	WorkerPoolSize  int           `envconfig:"WORKER_POOL_SIZE" default:"10"`
	TimeoutMs       int           `envconfig:"TIMEOUT_MS" default:"3000"`
	IngestAuthToken string        `envconfig:"INGEST_AUTH_TOKEN"`
}

type CollectorConfig struct {
	Port            string        `envconfig:"PORT" default:":8080"`
	MetricsPort     string        `envconfig:"METRICS_PORT"`
	DSN             string        `envconfig:"DB_DSN" default:"host=127.0.0.1 port=5432 user=monitor password=dev dbname=metrics sslmode=disable"`
	MaxConnections  int           `envconfig:"DB_MAX_CONNS" default:"20"`
	BatchSize       int           `envconfig:"BATCH_SIZE" default:"100"`
	BatchInterval   time.Duration `envconfig:"BATCH_INTERVAL" default:"500ms"`
	ResultsBufSize  int           `envconfig:"RESULTS_BUF_SIZE" default:"1000"`
	WSWriteTimeout  time.Duration `envconfig:"WS_WRITE_TIMEOUT" default:"10s"`
	DevMode         bool          `envconfig:"DEV_MODE" default:"true"`
	IngestAuthToken string        `envconfig:"INGEST_AUTH_TOKEN"`
	AllowedOrigins  string        `envconfig:"ALLOWED_ORIGINS" default:"http://localhost:8080,http://127.0.0.1:8080"`
	HistoryLimit    int           `envconfig:"HISTORY_LIMIT" default:"500"`
}

func LoadAgent() (*AgentConfig, error) {
	var cfg AgentConfig
	if err := envconfig.Process("", &cfg); err != nil {
		return nil, fmt.Errorf("failed to load agent config: %w", err)
	}

	if cfg.CollectorURL == "" {
		return nil, fmt.Errorf("COLLECTOR_URL environment variable is required")
	}

	for i, t := range cfg.Targets {
		cfg.Targets[i] = strings.TrimSpace(t)
	}
	if len(cfg.Targets) == 0 {
		return nil, fmt.Errorf("no targets specified")
	}
	return &cfg, nil
}

func LoadCollector() (*CollectorConfig, error) {
	var cfg CollectorConfig
	if err := envconfig.Process("", &cfg); err != nil {
		return nil, fmt.Errorf("failed to load collector config: %w", err)
	}
	
	// Валидация HistoryLimit для предотвращения SQL-инъекции через LIMIT
	if cfg.HistoryLimit <= 0 || cfg.HistoryLimit > 10000 {
		return nil, fmt.Errorf("HISTORY_LIMIT must be between 1 and 10000, got %d", cfg.HistoryLimit)
	}
	
	// Валидация других критичных параметров
	if cfg.BatchSize <= 0 || cfg.BatchSize > 10000 {
		return nil, fmt.Errorf("BATCH_SIZE must be between 1 and 10000, got %d", cfg.BatchSize)
	}
	if cfg.ResultsBufSize <= 0 || cfg.ResultsBufSize > 100000 {
		return nil, fmt.Errorf("RESULTS_BUF_SIZE must be between 1 and 100000, got %d", cfg.ResultsBufSize)
	}
	
	return &cfg, nil
}
