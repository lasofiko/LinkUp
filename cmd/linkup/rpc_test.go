package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/config"
	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/profilemock"
	"github.com/lasofiko/LinkUp/internal/ranking"
	pb "github.com/lasofiko/LinkUp/internal/ranking/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// Real gRPC over loopback TCP; closing listener also terminates existing connections.
func startRPC(t *testing.T, address string, service pb.RankingServer) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	pb.RegisterRankingServer(server, service)
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	go func() {
		_ = server.Serve(listener)
		server.Stop()
	}()
	return listener
}

func testConfig(t *testing.T) config.Config {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Store.Backend = "memory"
	cfg.CommandTimeout = 3 * time.Second
	cfg.ProfileTimeout = 500 * time.Millisecond
	cfg.ActiveRequests = 4
	cfg.QueuedRequests = 8
	cfg.ProfileMaxBody = 64 << 10
	return cfg
}

type heldRanking struct {
	ranking.Service
	entered chan struct{}
	release chan struct{}
}

func (s *heldRanking) Rank(ctx context.Context, req *pb.RankRequest) (*pb.RankResponse, error) {
	close(s.entered)
	select {
	case <-s.release:
		return s.Service.Rank(ctx, req)
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
}

func waitChannel(t *testing.T, ch <-chan struct{}, name string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for %s", name)
	}
}

func TestRPCShutdown(t *testing.T) {
	for _, forced := range []bool{false, true} {
		name := "graceful"
		if forced {
			name = "forced"
		}
		t.Run(name, func(t *testing.T) {
			profile := httptest.NewServer(profilemock.NewHandler())
			defer profile.Close()
			rank := &heldRanking{entered: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(rank.release) }) }
			defer release()
			listener := startRPC(t, "127.0.0.1:0", rank)
			cfg := testConfig(t)
			cfg.ProfileBaseURL = profile.URL
			cfg.RankingAddress = listener.Addr().String()
			app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = app.close() }()
			finished := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(finished)
				app.handler.ServeHTTP(w, r)
			}))
			originalClose := app.close
			var closedResources bool
			app.close = func() error {
				closedResources = true
				return originalClose()
			}
			defer server.Close()
			// Дождаться двух фоновых проверок готовности перед активным RPC.
			until := time.Now().Add(3 * time.Second)
			for {
				readyCtx, readyCancel := context.WithTimeout(context.Background(), time.Second)
				readyErr := app.admission.Readiness(readyCtx)
				readyCancel()
				if readyErr == nil {
					break
				}
				if time.Now().After(until) {
					t.Fatalf("backend did not become ready: %v", readyErr)
				}
				time.Sleep(20 * time.Millisecond)
			}
			req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/me/discovery", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(handler.DemoUserHeader, "1")
			type result struct {
				status int
				err    error
			}
			response := make(chan result, 1)
			go func() {
				resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
				if err != nil {
					response <- result{err: err}
					return
				}
				_ = resp.Body.Close()
				response <- result{status: resp.StatusCode}
			}()
			waitChannel(t, rank.entered, "active ranking RPC")
			budget := 2 * time.Second
			if forced {
				budget = 40 * time.Millisecond
			}
			stopped := make(chan error, 1)
			go func() { stopped <- shutdown(server.Config, app, nil, budget) }()
			// Drain is irreversible; readiness must flip before allowing Rank to finish.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			for !errors.Is(app.admission.Readiness(ctx), domain.ErrNotReady) {
				if ctx.Err() != nil {
					t.Fatal("drain did not start")
				}
				time.Sleep(time.Millisecond)
			}
			if !forced {
				release()
			}
			select {
			case err := <-stopped:
				if forced && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("forced: %v", err)
				}
				if !forced && err != nil {
					t.Fatalf("graceful: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("shutdown did not finish")
			}
			// In the forced case Rank is still held on the remote server: the backend
			// must have canceled the local RPC call and returned from its handler.
			waitChannel(t, finished, "backend handler completion")
			if !closedResources {
				t.Fatal("shutdown did not close resources")
			}
			select {
			case got := <-response:
				if forced && got.err == nil {
					t.Fatalf("forced RPC unexpectedly returned HTTP %d", got.status)
				}
				if !forced && (got.err != nil || got.status != 200) {
					t.Fatalf("graceful RPC: %+v", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("HTTP client still waiting")
			}
		})
	}
}
