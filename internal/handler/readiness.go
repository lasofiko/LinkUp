package handler

import (
	"context"
	"sync"
	"time"
)

// ReadinessProbe проверяет зависимости backend (БД + схема, ranking RPC).
type ReadinessProbe func(ctx context.Context) error

// ReadinessMonitor — фоновый worker готовности. Проверяет зависимости раз
// в interval; handler readiness читает только снимок в памяти и никогда не
// ходит в БД/ranking. Начально ready=false; переход в ready=true требует
// required подряд успешных проверок. Снимок старше ttl считается просроченным
// (ready=false), даже если worker не успел обновить его.
type ReadinessMonitor struct {
	interval time.Duration
	ttl      time.Duration
	required int
	probe    ReadinessProbe
	now      func() time.Time

	mu        sync.RWMutex
	ready     bool
	updatedAt time.Time
	successes int
	lastErr   error
	running   bool

	stopOnce sync.Once
	cancel   context.CancelFunc
	done     chan struct{}
}

func NewReadinessMonitor(interval, ttl time.Duration, required int, probe ReadinessProbe) *ReadinessMonitor {
	if required <= 0 {
		required = 2
	}
	return &ReadinessMonitor{
		interval: interval,
		ttl:      ttl,
		required: required,
		probe:    probe,
		now:      time.Now,
		done:     make(chan struct{}),
	}
}

// Start запускает фоновый worker один раз. Контекст остановки worker
// независим от drain admission: проба не может отменить drain и наоборот.
func (m *ReadinessMonitor) Start(parent context.Context) {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	m.running = true
	ctx, cancel := context.WithCancel(parent)
	m.cancel = cancel
	m.mu.Unlock()

	go func() {
		defer close(m.done)
		m.runOnce(ctx)
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.runOnce(ctx)
			}
		}
	}()
}

func (m *ReadinessMonitor) runOnce(ctx context.Context) {
	if m.probe == nil {
		m.record(nil)
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, m.interval)
	defer cancel()
	err := m.probe(probeCtx)
	if ctx.Err() != nil {
		return
	}
	m.record(err)
}

func (m *ReadinessMonitor) record(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updatedAt = m.now()
	m.lastErr = err
	if err != nil {
		m.successes = 0
		m.ready = false
		return
	}
	m.successes++
	if m.successes >= m.required {
		m.ready = true
	}
}

// Ready читает снимок готовности. Сетевых проверок не выполняет.
func (m *ReadinessMonitor) Ready() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.running || !m.ready {
		return false
	}
	if m.ttl > 0 && m.now().Sub(m.updatedAt) > m.ttl {
		return false
	}
	return true
}

// Stop останавливает worker и ждёт завершения текущей итерации.
// Вызывается только из shutdown после завершения HTTP-сервера.
func (m *ReadinessMonitor) Stop() error {
	m.mu.RLock()
	running := m.running
	m.mu.RUnlock()
	if !running {
		return nil
	}
	m.stopOnce.Do(func() { m.cancel() })
	<-m.done
	return nil
}
