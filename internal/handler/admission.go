package handler

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/lasofiko/LinkUp/internal/domain"
)

// Admission is shared by all business routes. Both active and queued requests
// occupy a place in total; health routes never acquire a place.
type Admission struct {
	total    chan struct{}
	active   chan struct{}
	drain    chan struct{}
	mu       sync.Mutex
	closed   bool
	ready    func(context.Context) error
	monitor  *ReadinessMonitor
	activeWG sync.WaitGroup
}

func NewAdmission(n, q int, ready func(context.Context) error) *Admission {
	return &Admission{total: make(chan struct{}, n+q), active: make(chan struct{}, n), drain: make(chan struct{}), ready: ready}
}

func (a *Admission) Drain() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.closed = true
		close(a.drain)
	}
}

// SetMonitor подключает фоновый монитор готовности: handler readiness
// и предпроверка бизнес-операций читают его снимок без сетевых вызовов.
func (a *Admission) SetMonitor(m *ReadinessMonitor) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.monitor = m
}

func (a *Admission) draining() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}

func (a *Admission) Readiness(ctx context.Context) error {
	if a.draining() {
		return domain.ErrNotReady
	}
	a.mu.Lock()
	monitor := a.monitor
	a.mu.Unlock()
	if monitor != nil {
		if !monitor.Ready() {
			return domain.ErrNotReady
		}
		return ctx.Err()
	}
	if a.ready != nil {
		if err := a.ready(ctx); err != nil {
			return fmt.Errorf("%w: %w", domain.ErrNotReady, err)
		}
	}
	if a.draining() {
		return domain.ErrNotReady
	}
	return ctx.Err()
}

func (a *Admission) acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.draining() {
		return nil, domain.ErrNotReady
	}
	select {
	case a.total <- struct{}{}:
	default:
		if a.draining() {
			return nil, domain.ErrNotReady
		}
		return nil, domain.ErrOverloaded
	}
	select {
	case <-ctx.Done():
		<-a.total
		return nil, ctx.Err()
	case <-a.drain:
		<-a.total
		return nil, domain.ErrNotReady
	case a.active <- struct{}{}:
	}
	release := func() { <-a.active; <-a.total }
	// Both select cases could be ready: recheck cancellation after acquisition.
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	if err := a.Readiness(ctx); err != nil {
		release()
		return nil, err
	}
	// The last check and admission are serialized with Drain. Once admitted,
	// the handler is active and can finish by the normal shutdown policy.
	a.mu.Lock()
	closed := a.closed
	err := ctx.Err()
	a.mu.Unlock()
	if closed || err != nil {
		release()
		if closed {
			return nil, domain.ErrNotReady
		}
		return nil, err
	}
	return release, nil
}

func (a *Admission) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release, err := a.acquire(r.Context())
		if err != nil {
			writeHandlerError(w, err)
			return
		}
		a.activeWG.Add(1)
		defer a.activeWG.Done()
		defer release()
		next.ServeHTTP(w, r)
	})
}

// Wait блокируется до завершения всех активных бизнес-handlers.
// Используется после server.Close() в shutdown, чтобы не закрывать
// пул БД и RPC-клиенты, пока handler ещё завершается.
func (a *Admission) Wait() {
	a.activeWG.Wait()
}

func (a *Admission) Health(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ready" || r.URL.Path == "/readyz" {
		if err := a.Readiness(r.Context()); err != nil {
			writeHandlerError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
