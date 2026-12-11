package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/profilemock"
	"github.com/lasofiko/LinkUp/internal/ranking"
)

func TestRuntimeHTTPDependencyModes(t *testing.T) {
	profile := httptest.NewServer(profilemock.NewHandler())
	defer profile.Close()
	rpcServer := startRPC(t, "127.0.0.1:0", ranking.Service{})
	cfg := testConfig(t)
	cfg.ProfileBaseURL = profile.URL
	cfg.RankingAddress = rpcServer.Addr().String()
	app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.close() }()
	server := httptest.NewServer(app.handler)
	defer server.Close()
	a := api{t: t, base: server.URL, client: &http.Client{Timeout: 5 * time.Second}}
	waitReady(t, a)
	for _, tc := range []struct {
		mode   string
		status int
		code   string
	}{
		{"missing", 404, "not_found"},
		{"error", 502, "dependency_failure"},
		{"slow", 504, "dependency_timeout"},
		{"large", 502, "dependency_failure"},
		{"ok", 200, ""},
	} {
		req, err := http.NewRequest(http.MethodPut, profile.URL+"/__admin/mode/"+tc.mode, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := a.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("mode %s: %d", tc.mode, resp.StatusCode)
		}
		// The legacy Profile API error modes do not change readiness.
		a.call(http.MethodGet, "/readyz", 0, "", 200, nil)
		if tc.status != 200 {
			a.failure(http.MethodPut, "/v1/me/likes/2", 1, "", tc.status, tc.code)
			if got := a.pair(http.MethodGet, "pairs", 1, 2); got.Liked || got.LikedBy || got.Mutual {
				t.Fatalf("mode %s changed pair: %+v", tc.mode, got)
			}
		} else if got := a.pair(http.MethodPut, "likes", 1, 2); !got.Liked {
			t.Fatal("recovery failed")
		}
	}
}
