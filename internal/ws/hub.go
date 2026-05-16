package ws

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"
)

// Prometheus metrics для WebSocket
var (
	wsClientsGauge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ws_clients_connected",
		Help: "Number of currently connected WebSocket clients",
	})
	wsDroppedCounter = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "ws_messages_dropped_total",
		Help: "Total messages dropped due to slow consumers",
	})
	wsBroadcastCounter = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "ws_broadcasts_total",
		Help: "Total broadcast attempts",
	})
)

func init() {
	prometheus.MustRegister(wsClientsGauge, wsDroppedCounter, wsBroadcastCounter)
}

type Message struct {
	Target    string  `json:"target"`
	LatencyMs float64 `json:"latency_ms"`
	StatusCode int     `json:"status_code"`
	Status    string  `json:"status"`
	Timestamp int64   `json:"ts"`
}

type Hub struct {
	clients      map[*client]bool
	register     chan *client
	unregister   chan *client
	broadcast    chan Message
	mu           sync.RWMutex
	logger       *slog.Logger
	writeTimeout time.Duration
}

type client struct {
	conn   *websocket.Conn
	send   chan Message
	ctx    context.Context
	cancel context.CancelFunc
}

func NewHub(logger *slog.Logger, writeTimeout time.Duration) *Hub {
	return &Hub{
		clients:      make(map[*client]bool),
		register:     make(chan *client, 64),
		unregister:   make(chan *client, 64),
		broadcast:    make(chan Message, 1024),
		logger:       logger,
		writeTimeout: writeTimeout,
	}
}

func (h *Hub) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			h.shutdown()
			return
		case c := <-h.register:
			h.mu.Lock()
			h.clients[c] = true
			h.mu.Unlock()
			wsClientsGauge.Set(float64(len(h.clients)))
			h.logger.Info("ws client connected", "count", len(h.clients))
		case c := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[c]; ok {
				delete(h.clients, c)
				c.cancel()
			}
			h.mu.Unlock()
			wsClientsGauge.Set(float64(len(h.clients)))
			h.logger.Info("ws client disconnected", "count", len(h.clients))
		case msg := <-h.broadcast:
			wsBroadcastCounter.Inc()
			h.mu.RLock()
			for c := range h.clients {
				select {
				case c.send <- msg:
				default:
					h.logger.Warn("ws client slow, dropping")
					wsDroppedCounter.Inc()
					delete(h.clients, c)
					close(c.send)
					c.cancel()
				}
			}
			h.mu.RUnlock()
		}
	}
}

func (h *Hub) Broadcast(msg Message) {
	select {
	case h.broadcast <- msg:
	default:
		h.logger.Warn("broadcast channel full")
	}
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		h.logger.Error("ws accept failed", "error", err)
		return
	}

	conn.SetReadLimit(512)

	ctx, cancel := context.WithCancel(context.Background())
	
	c := &client{
		conn:   conn,
		send:   make(chan Message, 256),
		ctx:    ctx,
		cancel: cancel,
	}

	select {
	case h.register <- c:
	default:
		conn.Close(websocket.StatusTryAgainLater, "server busy")
		cancel()
		return
	}

	go h.writePump(c)
	go h.readPump(c)
}

func (h *Hub) writePump(c *client) {
	defer func() {
		c.conn.Close(websocket.StatusNormalClosure, "")
		h.unregister <- c
	}()

	// ✅ Тикер для отправки Ping каждые 30 секунд (требование спецификации)
	pingTicker := time.NewTicker(30 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-pingTicker.C:
			// Явный отправляем Ping для поддержания соединения и детекта dead clients
			writeCtx, cancel := context.WithTimeout(c.ctx, h.writeTimeout)
			err := c.conn.Ping(writeCtx)
			cancel()
			if err != nil {
				h.logger.Warn("ws ping failed, closing connection", "error", err)
				return
			}
		case msg, ok := <-c.send:
			if !ok {
				return
			}
			data, err := json.Marshal(msg)
			if err != nil {
				h.logger.Error("ws marshal failed", "error", err)
				return
			}
			writeCtx, cancel := context.WithTimeout(c.ctx, h.writeTimeout)
			err = c.conn.Write(writeCtx, websocket.MessageText, data)
			cancel()
			if err != nil {
				h.logger.Debug("ws write failed", "error", err)
				return
			}
		}
	}
}

func (h *Hub) readPump(c *client) {
	defer func() {
		c.cancel()
	}()

	for {
		_, _, err := c.conn.Read(c.ctx)
		if err != nil {
			status := websocket.CloseStatus(err)
			if status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway {
				return
			}
			h.logger.Debug("ws read error", "error", err, "status", status)
			return
		}
	}
}

func (h *Hub) shutdown() {
	h.logger.Info("shutting down ws hub")
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.cancel()
		close(c.send)
	}
}