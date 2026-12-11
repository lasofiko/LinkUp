package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func TestReadinessMonitorLifecycle(t *testing.T) {
	now := time.Unix(1000, 0)
	var calls atomic.Int32
	var probeErr error
	m := NewReadinessMonitor(time.Second, 3*time.Second, 2, func(context.Context) error {
		calls.Add(1)
		return probeErr
	})
	m.now = func() time.Time { return now }
	if m.Ready() {
		t.Fatal("monitor must start not-ready")
	}
	m.Start(context.Background())
	defer func() { _ = m.Stop() }()

	waitForCalls(t, &calls, 1)
	if m.Ready() {
		t.Fatal("one successful check is not enough: need two")
	}
	waitForCalls(t, &calls, 2)
	if !m.Ready() {
		t.Fatal("two successful checks must make monitor ready")
	}
	callsBefore := calls.Load()
	a := NewAdmission(1, 1, nil)
	a.SetMonitor(m)
	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		a.Health(w, httptest.NewRequest(http.MethodGet, "/ready", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("/ready: status=%d", w.Code)
		}
	}
	if calls.Load() != callsBefore {
		t.Fatalf("readiness handler called probe: %d -> %d", callsBefore, calls.Load())
	}

	// Просроченный снимок (старше TTL) не считается готовым.
	now = now.Add(3*time.Second + time.Millisecond)
	if m.Ready() {
		t.Fatal("stale snapshot older than TTL must be not-ready")
	}
	now = now.Add(-3*time.Second - time.Millisecond)

	// Сбой сбрасывает готовность сразу; восстановление требует снова 2 проверки.
	probeErr = errors.New("db down")
	m.record(errors.New("db down"))
	if m.Ready() {
		t.Fatal("failed check must clear readiness immediately")
	}
	probeErr = nil
	m.record(nil)
	if m.Ready() {
		t.Fatal("first check after failure is not enough")
	}
	m.record(nil)
	if !m.Ready() {
		t.Fatal("second check after failure must restore readiness")
	}
}

func TestReadinessProbeCannotCancelDrain(t *testing.T) {
	m := NewReadinessMonitor(time.Second, 3*time.Second, 2, nil)
	m.Start(context.Background())
	defer func() { _ = m.Stop() }()
	a := NewAdmission(1, 1, nil)
	a.SetMonitor(m)

	deadline := time.Now().Add(2 * time.Second)
	for !m.Ready() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !m.Ready() {
		t.Fatal("monitor should become ready")
	}
	// Начало drain делает readiness false, но не останавливает сам монитор.
	a.Drain()
	w := httptest.NewRecorder()
	a.Health(w, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("ready during drain: status=%d", w.Code)
	}
	if !m.Ready() {
		t.Fatal("probe cancelled drain state")
	}
	if err := a.Readiness(context.Background()); !errors.Is(err, domain.ErrNotReady) {
		t.Fatalf("readiness during drain: %v", err)
	}
	// /live всегда 200, пока процесс жив.
	w = httptest.NewRecorder()
	a.Health(w, httptest.NewRequest(http.MethodGet, "/live", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("live during drain: status=%d", w.Code)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

func waitForCalls(t *testing.T, calls *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() < want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// Даём record() завершиться после инкремента счётчика.
	time.Sleep(10 * time.Millisecond)
	if calls.Load() < want {
		t.Fatalf("probe calls=%d, want >= %d", calls.Load(), want)
	}
}
