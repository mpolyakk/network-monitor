package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"network-monitor/internal/config"
	"network-monitor/internal/prober"
	"network-monitor/internal/worker"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Prometheus metrics
var (
	metricsSent = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "agent_metrics_sent_total",
		Help: "Total number of metrics sent to collector",
	}, []string{"target", "status"})
	metricsDropped = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "agent_metrics_dropped_total",
		Help: "Total number of metrics dropped due to backpressure",
	}, []string{"target", "reason"})
	sendQueueDepth = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "agent_send_queue_depth",
		Help: "Current depth of the send queue",
	})
)

func init() {
	prometheus.MustRegister(metricsSent, metricsDropped, sendQueueDepth)
}

// Глобальный HTTP-клиент для пробинга с tuned transport
var probeHTTPClient = &http.Client{
	Timeout: 30 * time.Second, // Будет переопределён через context.WithTimeout в prober
	Transport: &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 10,
		MaxConnsPerHost:     50,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		DisableKeepAlives:   false, 
		ForceAttemptHTTP2:   true,
	},
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg, err := config.LoadAgent()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Передаём таймаут из конфига в глобальный клиент
	probeHTTPClient.Timeout = time.Duration(cfg.TimeoutMs) * time.Millisecond

	pool := worker.New(ctx, cfg.WorkerPoolSize, time.Duration(cfg.TimeoutMs)*time.Millisecond, cfg.WorkerPoolSize*2, probeHTTPClient, slog.Default())
	pool.Start()

	ticker := time.NewTicker(cfg.ProbeInterval)
	dispatcherDone := make(chan struct{})

	// HTTP клиент для отправки в коллектор (отдельный от probe-клиента)
	ingestHTTPClient := &http.Client{
		Timeout: 10 * time.Second,
	}

	// Буферизированный канал + пул отправителей
	sendCh := make(chan prober.Result, cfg.WorkerPoolSize*2)
	var sendWg sync.WaitGroup
	senderCount := min(2, cfg.WorkerPoolSize)
	for i := 0; i < senderCount; i++ {
		sendWg.Add(1)
		go func(id int) {
			defer sendWg.Done()
			sendWorker(ctx, id, ingestHTTPClient, cfg.CollectorURL, cfg.AgentID, sendCh, slog.Default())
		}(i)
	}

	// Metrics endpoint
	http.Handle("/metrics", promhttp.Handler())
	go func() {
		addr := ":9090"
		slog.Info("starting metrics server", "addr", addr)
		if err := http.ListenAndServe(addr, nil); err != nil && err != http.ErrServerClosed {
			slog.Error("metrics server failed", "error", err)
		}
	}()

	go func() {
		defer close(dispatcherDone)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				slog.Info("dispatcher: context cancelled, stopping")
				return
			case <-ticker.C:
            for _, target := range cfg.Targets {
                if err := pool.Submit(target); err != nil {
                    if err == context.DeadlineExceeded {
                        slog.Debug("task dropped (backpressure)", "target", target)
                        metricsDropped.WithLabelValues(target, "queue_full").Inc()
                    } else {
                        slog.Warn("failed to submit task", "target", target, "error", err)
                    }
                }
            }
        }
		}
	}()

	slog.Info("agent running", "agent_id", cfg.AgentID, "targets", len(cfg.Targets), "pool_size", cfg.WorkerPoolSize, "collector", cfg.CollectorURL)

resultsLoop:
	for {
		select {
		case res, ok := <-pool.Results():
			if !ok {
				break resultsLoop
			}

			slog.Info("probe result",
				"target", res.Target,
				"status", res.Status,
				"latency_ms", res.LatencyMs,
				"err", res.Error)

			select {
			case sendCh <- res:
				sendQueueDepth.Set(float64(len(sendCh)))
			default:
				slog.Warn("send queue full, dropping metric", "target", res.Target)
				metricsDropped.WithLabelValues(res.Target, "send_queue_full").Inc()
			}

		case <-ctx.Done():
			slog.Info("main: context cancelled, stopping result processing")
			break resultsLoop
		}
	}

	slog.Info("calling pool.Stop()...")
	pool.Stop()

	close(sendCh)
	sendWg.Wait()

	<-dispatcherDone
	slog.Info("agent shutdown complete")
}

// sendWorker: воркер для отправки метрик (фикс goroutine leak)
func sendWorker(ctx context.Context, id int, client *http.Client, collectorURL, agentID string, ch <-chan prober.Result, logger *slog.Logger) {
	logger.Info("send worker started", "id", id)
	defer logger.Info("send worker stopped", "id", id)

	for {
		select {
		case <-ctx.Done():
			logger.Info("send worker: context cancelled", "id", id)
			return
		case res, ok := <-ch:
			if !ok {
				logger.Info("send worker: channel closed", "id", id)
				return
			}
			sendToCollector(ctx, client, collectorURL, agentID, res, logger)
		}
	}
}

// Отправка метрики в коллектор
func sendToCollector(ctx context.Context, client *http.Client, collectorURL, agentID string, res prober.Result, logger *slog.Logger) {
	// Формируем payload
	payload := map[string]interface{}{
		"agent_id":    agentID,
		"timestamp":   res.Timestamp.UTC().Format(time.RFC3339Nano),
		"target":      res.Target,
		"latency_ms":  res.LatencyMs,
		"status_code": res.StatusCode,
		"status":      res.Status,
		"error":       res.Error,
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		slog.Error("failed to marshal metric", "error", err)
		return
	}

	// Создаём запрос
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, collectorURL, bytes.NewReader(jsonData))
	if err != nil {
		slog.Warn("failed to create request", "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if token := os.Getenv("INGEST_AUTH_TOKEN"); token != "" {
		req.Header.Set("X-Ingest-Token", token)
	}

	// Отправляем
	resp, err := client.Do(req)
	if err != nil {
		logger.Warn("failed to send metric to collector", "error", err)
		return
	}
	defer resp.Body.Close()

	// Проверяем ответ
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		logger.Warn("collector rejected metric", "status", resp.StatusCode)
		return
	}

	metricsSent.WithLabelValues(res.Target, res.Status).Inc()
	logger.Debug("metric sent successfully", "target", res.Target, "status", res.Status)
}
