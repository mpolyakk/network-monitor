package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"network-monitor/internal/config"
	"network-monitor/internal/storage"
	"network-monitor/internal/ws"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

type Handler struct {
	cfg    *config.CollectorConfig
	store  *storage.Storage
	wsHub  *ws.Hub
	logger *slog.Logger
}

func NewHandler(cfg *config.CollectorConfig, store *storage.Storage, wsHub *ws.Hub, logger *slog.Logger) *Handler {
	return &Handler{cfg: cfg, store: store, wsHub: wsHub, logger: logger}
}

func (h *Handler) Routes() http.Handler {
	r := chi.NewRouter()
	
	// CORS middleware ORS с поддержкой конфигируемых оригинов	
	allowedOrigins := []string{}
	if h.cfg.DevMode {
		allowedOrigins = []string{"*"}
	} else {
		for _, origin := range strings.Split(h.cfg.AllowedOrigins, ",") {
			origin = strings.TrimSpace(origin)
			if origin != "" {
				allowedOrigins = append(allowedOrigins, origin)
			}
		}
	}
	
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   allowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-Ingest-Token"},
		ExposedHeaders:   []string{"Link", "Retry-After"},
		AllowCredentials: !h.cfg.DevMode,
		MaxAge:           300,
	}))
	
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)

	// Serve static files (CSS, JS)
	r.Get("/static/*", func(w http.ResponseWriter, r *http.Request) {
		http.StripPrefix("/static/", http.FileServer(http.Dir("web/static"))).ServeHTTP(w, r)
	})

	// Главная страница с HTMX
	r.Get("/", h.indexPage)

	r.Get("/healthz", h.healthCheck)
	r.Get("/api/v1/services", h.getServices)
	r.Get("/api/v1/history", h.getHistory)
	r.Post("/api/v1/ingest", h.ingestMetric)
	r.Get("/ws", h.wsHub.ServeHTTP)

	return r
}

// indexPage: GET / — отдаёт HTML-дашборд
func (h *Handler) indexPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	http.ServeFile(w, r, "web/templates/index.html")
}


func (h *Handler) healthCheck(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

// ingestMetric: POST /api/v1/ingest
// Принимает метрику от агента, кладёт в async queue, отвечает 202
func (h *Handler) ingestMetric(w http.ResponseWriter, r *http.Request) {
	// 🔑 Проверка токена аутентификации
	if h.cfg.IngestAuthToken != "" {
		token := r.Header.Get("X-Ingest-Token")
		if token != h.cfg.IngestAuthToken {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
	}
	
	var m storage.Measurement
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		http.Error(w, `{"error":"invalid json"}`, http.StatusBadRequest)
		return
	}

	// Валидация обязательных полей
	if m.Target == "" || m.Status == "" {
		http.Error(w, `{"error":"missing required fields"}`, http.StatusBadRequest)
		return
	}

	// Авто-регистрация сервиса
	_ = h.store.RegisterService(r.Context(), m.Target, m.Target)

	// Асинхронная запись (не блокирует)
	if err := h.store.Ingest(m); err != nil {
		h.logger.Warn("ingest backpressure", "error", err)
		w.Header().Set("Retry-After", "2")
		http.Error(w, `{"error":"server busy"}`, http.StatusServiceUnavailable)
		return
	}

	// Отправляем в WebSocket для real-time обновления
	h.wsHub.Broadcast(ws.Message{
		Target:    m.Target,
		LatencyMs: m.LatencyMs,
		StatusCode: m.StatusCode,
		Status:    m.Status,
		Timestamp: m.Time.UnixMilli(),
	})

	w.WriteHeader(http.StatusAccepted)
}

// getServices: GET /api/v1/services
// Возвращает последние статусы всех сервисов (для HTMX initial load)
func (h *Handler) getServices(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	results, err := h.store.GetLatest(ctx)
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(results)
}

// getHistory: GET /api/v1/history?target=...&window=5m&interval=1s
func (h *Handler) getHistory(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("target")
	if target == "" {
		http.Error(w, `{"error":"target required"}`, http.StatusBadRequest)
		return
	}

	window, err := time.ParseDuration(r.URL.Query().Get("window"))
	if err != nil || window == 0 {
		window = 5 * time.Minute // default
	}

	interval, err := time.ParseDuration(r.URL.Query().Get("interval"))
	if err != nil || interval == 0 {
		interval = 10 * time.Second // default
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	results, err := h.store.GetHistory(ctx, target, window, interval)
	if err != nil {
		h.logger.Error("failed to get history", "error", err, "target", target)
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(results); err != nil {
		h.logger.Error("failed to encode history", "error", err)
	}
}