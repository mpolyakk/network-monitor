package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"network-monitor/internal/api"
	"network-monitor/internal/config"
	"network-monitor/internal/storage"
	"network-monitor/internal/ws"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg, err := config.LoadCollector()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	slog.Info("debug DSN", "value", cfg.DSN)
	// Инициализация хранилища
	store, err := storage.New(ctx, cfg, slog.Default())
	if err != nil {
		slog.Error("failed to init storage", "error", err)
		os.Exit(1)
	}

	// Инициализация WebSocket hub
	wsHub := ws.NewHub(slog.Default(), cfg.WSWriteTimeout)
	go wsHub.Run(ctx)

	// HTTP handler
	handler := api.NewHandler(cfg, store, wsHub, slog.Default())

	// Metrics endpoint
	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)

	// Prometheus metrics
	r.Handle("/metrics", promhttp.Handler())

	r.Mount("/", handler.Routes())

	appServer := &http.Server{
		Addr:    cfg.Port,
		Handler: r, 
	}

	// Опциональный отдельный сервер для метрик
	var metricsServer *http.Server
	if cfg.MetricsPort != "" && cfg.MetricsPort != cfg.Port {
		metricsMux := http.NewServeMux()
		metricsMux.Handle("/metrics", promhttp.Handler())
		
		metricsServer = &http.Server{
			Addr:    cfg.MetricsPort,
			Handler: metricsMux,
		}
		
		go func() {
			slog.Info("starting metrics server", "addr", cfg.MetricsPort)
			if err := metricsServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("metrics server failed", "error", err)
			}
		}()
	}

	// Запуск основного сервера
	go func() {
		slog.Info("starting collector", "addr", cfg.Port)
		if err := appServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", "error", err)
		}
	}()

	// Ожидание сигнала завершения
	<-ctx.Done()
	slog.Info("shutdown signal received")

	// Graceful shutdown
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := store.Close(shutdownCtx); err != nil {
		slog.Error("storage close failed", "error", err)
	}
	if err := appServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("app server shutdown failed", "error", err)
	}
	if metricsServer != nil {
		if err := metricsServer.Shutdown(shutdownCtx); err != nil {
			slog.Error("metrics server shutdown failed", "error", err)
		}
	}

	slog.Info("collector shutdown complete")
}