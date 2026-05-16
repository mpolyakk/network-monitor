package worker

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"network-monitor/internal/prober"
)

type Pool struct {
	ctx        context.Context
	cancel     context.CancelFunc
	tasks      chan string
	results    chan prober.Result
	workers    int
	timeout    time.Duration
	httpClient *http.Client 
	wg         sync.WaitGroup
	logger     *slog.Logger
}

func New(ctx context.Context, workerCount int, timeout time.Duration, resultBufSize int, httpClient *http.Client, logger *slog.Logger) *Pool {
	ctx, cancel := context.WithCancel(ctx)
	return &Pool{
		ctx:        ctx,
		cancel:     cancel,
		tasks:      make(chan string, workerCount),
		results:    make(chan prober.Result, resultBufSize),
		workers:    workerCount,
		timeout:    timeout,
		httpClient: httpClient, 
		logger:     logger,
	}
}

func (p *Pool) Start() {
	p.logger.Info("starting worker pool", "count", p.workers)
	for i := 0; i < p.workers; i++ {
		p.wg.Add(1)
		go func(id int) {
			defer p.wg.Done()
			p.workerLoop(id)
		}(i)
	}
}

func (p *Pool) workerLoop(id int) {
	for {
		select {
		case <-p.ctx.Done():
			p.logger.Debug("worker: context cancelled", "id", id)
			return
		case target, ok := <-p.tasks:
			if !ok {
				p.logger.Debug("worker: tasks channel closed", "id", id)
				return
			}
			// ✅ Передаём httpClient в Probe
			res := prober.Probe(p.ctx, target, p.timeout, p.httpClient)
			
			// 🔑 Non-blocking send с политикой drop при переполнении
			select {
			case p.results <- res:
				// Успешная отправка
			case <-p.ctx.Done():
				p.logger.Debug("worker: dropping result, shutting down", "id", id)
				return
			default:
				// Канал переполнен — дропаем результат (backpressure)
				p.logger.Warn("result queue full, dropping metric", "target", target, "worker_id", id)
			}
		}
	}
}

func (p *Pool) Submit(target string) error {
	select {
	case p.tasks <- target:
		return nil
	case <-p.ctx.Done():
		return context.Canceled
	default:
		return context.DeadlineExceeded
	}
}

func (p *Pool) Results() <-chan prober.Result {
	return p.results
}

func (p *Pool) Stop() {
	p.logger.Info("stopping worker pool...")
	
	p.cancel()
	close(p.tasks)
	
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	
	select {
	case <-done:
		p.logger.Info("all workers finished")
	case <-time.After(5 * time.Second):
		p.logger.Warn("timeout waiting for workers, forcing shutdown")
	}
	
	close(p.results)
	p.logger.Info("worker pool stopped")
}