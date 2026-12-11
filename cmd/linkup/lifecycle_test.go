package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/profilemock"
	"github.com/lasofiko/LinkUp/internal/ranking"
)

func TestCleanupStackLIFOAndErrorJoin(t *testing.T) {
	var order []string
	sentinel := errors.New("close failed")
	var stack cleanupStack
	stack.add(func() error { order = append(order, "first"); return sentinel })
	stack.add(func() error { order = append(order, "second"); return nil })
	stack.add(func() error { order = append(order, "third"); return sentinel })
	err := stack.close()
	if len(order) != 3 || order[0] != "third" || order[1] != "second" || order[2] != "first" {
		t.Fatalf("cleanup order: %v", order)
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("cleanup errors lost: %v", err)
	}
	if again := stack.close(); again != nil {
		t.Fatalf("second close must be no-op: %v", err)
	}
}

func TestRankingFallbackKeepsReadinessAndDiscovery(t *testing.T) {
	profile := httptest.NewServer(profilemock.NewHandler())
	defer profile.Close()
	rpcServer := startRPC(t, "127.0.0.1:0", ranking.Service{})
	cfg := testConfig(t)
	cfg.ProfileBaseURL = profile.URL
	cfg.RankingAddress = rpcServer.Addr().String()
	cfg.RankingFallback = true
	app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.close() }()
	if err := rpcServer.Close(); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(app.handler)
	defer server.Close()
	a := api{t: t, base: server.URL, client: &http.Client{Timeout: 2 * time.Second}}
	waitReady(t, a)
	// Отказ ranking при fallback не закрывает readiness и не ломает выдачу.
	a.call(http.MethodGet, "/ready", 0, "", 200, nil)
	resp, err := a.client.Do(mustRequest(t, http.MethodGet, server.URL+"/v1/me/discovery", "1"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("discovery with ranking fallback: status=%d", resp.StatusCode)
	}
}

func mustRequest(t *testing.T, method, url, user string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if user != "" {
		req.Header.Set(handler.DemoUserHeader, user)
	}
	return req
}
