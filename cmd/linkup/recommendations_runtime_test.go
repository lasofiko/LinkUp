package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/handler"
)

func TestRecommendationsRouteInRuntime(t *testing.T) {
	cfg := testConfig(t)
	cfg.RankingAddress = "local"
	cfg.RecommendationMode = ""
	cfg.RecommendationWorkers = 4

	app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.close() }()
	server := httptest.NewServer(app.handler)
	defer server.Close()

	a := api{t: t, base: server.URL, client: &http.Client{Timeout: 5 * time.Second}}
	waitReady(t, a)
	var response handler.DiscoveryResponse
	a.call(http.MethodGet, "/v1/me/recommendations?limit=2&offset=1", 1, "", http.StatusOK, &response)
	if response.Limit != 2 || response.Offset != 1 {
		t.Fatalf("pagination: %+v", response)
	}
	if response.Fallback == nil || !*response.Fallback {
		t.Fatalf("local ranking must report fallback: %+v", response.Fallback)
	}
	data, err := json.Marshal(response.Items)
	if err != nil || len(data) == 0 {
		t.Fatalf("items: %v %v", data, err)
	}
	if len(response.Items) > 2 {
		t.Fatalf("limit not applied: %d items", len(response.Items))
	}
}
