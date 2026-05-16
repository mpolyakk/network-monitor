package prober

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

type Result struct {
	Target      string    `json:"target"`
	LatencyMs   float64   `json:"latency_ms"`
	StatusCode  int       `json:"status_code"`
	Status      string    `json:"status"` // up, down, timeout, error
	Error       string    `json:"error,omitempty"`
	Timestamp   time.Time `json:"timestamp"` 
	Attempts    int       `json:"attempts"`
}

// Probe выполняет HTTP GET с таймаутом, замеряет RTT и делает до 2 ретраев при 5xx.
// Принимает http.Client для reuse TCP-соединений (лучше производительность, нет потерь данных)
func Probe(ctx context.Context, target string, timeout time.Duration, httpClient *http.Client) Result {
	probeStart := time.Now().UTC()
	
	var lastErr error
	var latency float64

	for attempt := 0; attempt < 3; attempt++ { // 1 основной + 2 ретрая
		probeCtx, cancel := context.WithTimeout(ctx, timeout)
		req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target, nil)
		if err != nil {
			cancel()
			return Result{
				Target:    target,
				Status:    "error",
				Error:     err.Error(),
				Timestamp: probeStart, 
				Attempts:  attempt + 1,
			}
		}

		// Используем переданный клиент с reuse-транспортом
		client := httpClient
		if client == nil {
			// Fallback для обратной совместимости
			client = &http.Client{Timeout: timeout}
		}
		
		start := time.Now()
		resp, err := client.Do(req)
		latency = float64(time.Since(start).Milliseconds())
		cancel()

		if err != nil {
			lastErr = err
			if attempt < 2 {
				backoff := time.Duration(100*(attempt+1)) * time.Millisecond
				time.Sleep(backoff)
				continue
			}
			return Result{
				Target:    target,
				Status:    "down",
				Error:     err.Error(),
				LatencyMs: latency,
				Timestamp: probeStart, 
				Attempts:  attempt + 1,
			}
		}

		if resp.StatusCode >= 500 {
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			if attempt < 2 {
				backoff := time.Duration(100*(attempt+1)) * time.Millisecond
				time.Sleep(backoff)
				continue
			}
			return Result{
				Target:     target,
				Status:     "down",
				Error:      lastErr.Error(),
				LatencyMs:  latency,
				StatusCode: resp.StatusCode,
				Timestamp:  probeStart, 
				Attempts:   attempt + 1,
			}
		}

		// Успешный ответ
		defer resp.Body.Close()
		status := "up"
		if resp.StatusCode >= 400 {
			status = "down"
		}
		return Result{
			Target:     target,
			LatencyMs:  latency,
			StatusCode: resp.StatusCode,
			Status:     status,
			Timestamp:  probeStart, 
			Attempts:   attempt + 1,
		}
	}

	// Fallback (не должно достигаться)
	return Result{
		Target:    target,
		Status:    "error",
		Error:     lastErr.Error(),
		LatencyMs: latency,
		Timestamp: probeStart, 
		Attempts:  3,
	}
}