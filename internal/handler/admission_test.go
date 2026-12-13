package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func waitCapacity(t *testing.T, a *Admission, want int) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for len(a.total) != want {
		select {
		case <-ticker.C:
		case <-timer.C:
			t.Fatalf("capacity=%d, want %d", len(a.total), want)
		}
	}
}

type admissionResult struct {
	release func()
	err     error
}

func waitAdmission(t *testing.T, ch <-chan admissionResult) admissionResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(2 * time.Second):
		t.Fatal("admission did not finish")
		return admissionResult{}
	}
}

func codeIs(t *testing.T, w *httptest.ResponseRecorder, status int, code string) ErrorResponse {
	t.Helper()
	var result ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != status || result.Code != code {
		t.Fatalf("status=%d body=%s; want %d %s", w.Code, w.Body.String(), status, code)
	}
	return result
}

func assertLoggedHTTPError(t *testing.T, logs *bytes.Buffer, response *httptest.ResponseRecorder, status int, code string) ErrorResponse {
	t.Helper()
	result := codeIs(t, response, status, code)
	requestID := response.Header().Get(RequestIDHeader)
	var entry struct {
		RequestID string `json:"request_id"`
		Status    int    `json:"status"`
		ErrorCode string `json:"error_code"`
	}
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatalf("invalid request log: %v", err)
	}
	if requestID == "" || entry.RequestID != requestID || entry.Status != status || entry.ErrorCode != code {
		t.Fatalf("request ID %q or HTTP error %d %s missing from log: %s", requestID, status, code, logs)
	}
	return result
}

func TestAdmissionQueueCancellation(t *testing.T) {
	a := NewAdmission(1, 1, nil)
	first, err := a.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if first != nil {
			first()
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	second := make(chan admissionResult, 1)
	go func() {
		release, err := a.acquire(ctx)
		second <- admissionResult{release, err}
	}()
	waitCapacity(t, a, 2)
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	third := RequestIDMiddleware(LoggingMiddleware(logger)(a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("overloaded request reached business handler")
	}))))
	w := httptest.NewRecorder()
	third.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/business", nil))
	assertLoggedHTTPError(t, &logs, w, http.StatusServiceUnavailable, "overloaded")
	for _, path := range []string{"/livez", "/readyz"} {
		w := httptest.NewRecorder()
		a.Health(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 200 {
			t.Fatalf("health %s blocked by full queue", path)
		}
	}
	cancel()
	if result := waitAdmission(t, second); !errors.Is(result.err, context.Canceled) {
		if result.release != nil {
			result.release()
		}
		t.Fatalf("queued cancellation: %v", result.err)
	}
	waitCapacity(t, a, 1)
	ctxNext, cancelNext := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelNext()
	next := make(chan admissionResult, 1)
	go func() {
		release, err := a.acquire(ctxNext)
		next <- admissionResult{release, err}
	}()
	waitCapacity(t, a, 2)
	first()
	first = nil
	result := waitAdmission(t, next)
	if result.err != nil {
		t.Fatal(result.err)
	}
	result.release()
	waitCapacity(t, a, 0)
}

func TestAdmissionDrainAndContextRecheck(t *testing.T) {
	a := NewAdmission(1, 1, nil)
	first, err := a.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	queued := make(chan admissionResult, 1)
	go func() {
		release, err := a.acquire(context.Background())
		queued <- admissionResult{release, err}
	}()
	waitCapacity(t, a, 2)
	a.Drain()
	if got := waitAdmission(t, queued); !errors.Is(got.err, domain.ErrNotReady) {
		if got.release != nil {
			got.release()
		}
		t.Fatalf("drain: %v", got.err)
	}
	if _, err := a.acquire(context.Background()); !errors.Is(err, domain.ErrNotReady) {
		t.Fatalf("new request after drain: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := NewAdmission(1, 0, func(context.Context) error { cancel(); return nil })
	if _, err := b.acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("context after active place acquired: %v", err)
	}
	waitCapacity(t, b, 0)
}

func TestAdmissionQueueUsesCommandBudget(t *testing.T) {
	a := NewAdmission(1, 1, nil)
	first, err := a.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	h := TimeoutMiddleware(20 * time.Millisecond)(a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("expired request reached business handler")
	})))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/business", nil))
	codeIs(t, w, 504, "dependency_timeout")
	waitCapacity(t, a, 1)
}

func TestAdmissionErrorContract(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{domain.ErrTransactionRetryable, "transaction_retryable"},
		{domain.ErrCommitUnconfirmed, "commit_unconfirmed"},
	} {
		w := httptest.NewRecorder()
		h := RequestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeHandlerError(w, tc.err)
		}))
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/business", nil))
		codeIs(t, w, 503, tc.code)
		if w.Header().Get(RequestIDHeader) == "" {
			t.Fatal("missing request ID")
		}
	}
}

func TestAdmissionNotReadySkipsBusiness(t *testing.T) {
	a := NewAdmission(1, 1, func(context.Context) error { return errors.New("offline") })
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("not-ready operation executed") }))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/business", nil))
	codeIs(t, w, 503, "not_ready")
	waitCapacity(t, a, 0)
}

func TestAdmissionDrainWaitsForAcquiredRequest(t *testing.T) {
	a := NewAdmission(2, 1, nil)
	release, err := a.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	a.Drain()

	waitReturned := make(chan struct{})
	go func() {
		a.Wait()
		close(waitReturned)
	}()
	select {
	case <-waitReturned:
		t.Fatal("Wait returned while an admitted request was still active")
	case <-time.After(30 * time.Millisecond):
	}
	release()
	release = nil
	select {
	case <-waitReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not unblock after handler exit")
	}
}
