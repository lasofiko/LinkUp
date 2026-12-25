package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/profilemock"
	"github.com/lasofiko/LinkUp/internal/ranking"
	"github.com/lasofiko/LinkUp/internal/ranking/testutil"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
)

func TestServerExitPreservesBothErrors(t *testing.T) {
	serveErr, closeErr := errors.New("listen failed"), errors.New("close failed")
	if err := serverExitError(serveErr, closeErr); !errors.Is(err, serveErr) || !errors.Is(err, closeErr) {
		t.Fatalf("lost server or cleanup error: %v", err)
	}
	if err := serverExitError(http.ErrServerClosed, nil); err != nil {
		t.Fatalf("normal shutdown: %v", err)
	}
	if err := serverExitError(http.ErrServerClosed, closeErr); !errors.Is(err, closeErr) {
		t.Fatalf("lost cleanup error: %v", err)
	}
}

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
	if err := rpcServer.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.close() }()
	server := httptest.NewServer(app.handler)
	defer server.Close()
	a := api{t: t, base: server.URL, client: &http.Client{Timeout: 2 * time.Second}}
	waitReady(t, a)
	// Ranking was down before the monitor started, so readiness cannot be stale.
	var discovery handler.DiscoveryResponse
	a.call(http.MethodGet, "/v1/me/discovery", 1, "", http.StatusOK, &discovery)
	if discovery.Fallback == nil || !*discovery.Fallback {
		t.Fatal("discovery did not report ranking fallback")
	}
	if !slices.ContainsFunc(discovery.Items, func(item handler.DiscoveryItem) bool {
		return item.UserID == 2
	}) {
		t.Fatalf("candidate 2 missing from fallback discovery: %+v", discovery.Items)
	}
	a.call(http.MethodGet, "/ready", 0, "", 200, nil)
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

func TestShutdownOrderHandlersThenMonitorThenClose(t *testing.T) {
	profile := httptest.NewServer(profilemock.NewHandler())
	defer profile.Close()
	rank := testutil.NewHeldRanking()
	rpcServer := startRPC(t, "127.0.0.1:0", rank)
	defer rank.Unblock()

	cfg := testConfig(t)
	cfg.ProfileBaseURL = profile.URL
	cfg.RankingAddress = rpcServer.Addr().String()
	app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}

	var order []string
	var mu sync.Mutex
	app.stopMonitor = func() error {
		mu.Lock()
		order = append(order, "monitor_stop")
		mu.Unlock()
		return nil
	}
	originalClose := app.close
	app.close = func() error {
		mu.Lock()
		order = append(order, "pool_close")
		mu.Unlock()
		return originalClose()
	}

	server := httptest.NewServer(app.handler)
	defer server.Close()
	waitReady(t, api{t: t, base: server.URL, client: &http.Client{Timeout: 3 * time.Second}})
	handlerDone := make(chan struct{})
	go func() {
		resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(mustRequest(t, http.MethodGet, server.URL+"/v1/me/discovery", "1"))
		if err == nil {
			_ = resp.Body.Close()
		}
		close(handlerDone)
	}()
	waitChannel(t, rank.Accepted, "active ranking RPC")

	stopped := make(chan error, 1)
	go func() { stopped <- shutdown(server.Config, app, nil, 50*time.Millisecond) }()
	if err := <-stopped; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected forced shutdown after deadline, got %v", err)
	}
	<-handlerDone

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "monitor_stop" || order[1] != "pool_close" {
		t.Fatalf("shutdown resource order: %v", order)
	}
}

// TestPersistenceWithoutSeed проверяет, что после полного пересоздания backend
// без миграций и seed конкретный match и профиль остаются в БД, а повтор
// команды продолжает работать по сохранённому состоянию.
func TestPersistenceWithoutSeed(t *testing.T) {
	if os.Getenv("LINKUP_ACCEPT_MVP") != "1" && os.Getenv("LINKUP_TEST_DATABASE_URL") == "" {
		t.Skip("set LINKUP_TEST_DATABASE_URL to run PostgreSQL persistence test")
	}
	dbURL := acceptanceDB(t)
	profile := httptest.NewServer(profilemock.NewHandler())
	defer profile.Close()
	rpcServer := startRPC(t, "127.0.0.1:0", ranking.Service{})

	cfg := testConfig(t)
	cfg.Store.Backend = "postgres"
	cfg.Store.DatabaseURL = dbURL.String()
	cfg.Store.MigrationsDir = "../../migrations"
	cfg.ProfileBaseURL = profile.URL
	cfg.RankingAddress = rpcServer.Addr().String()

	// Единственная инициализация схемы и демо-данных.
	setup, err := postgres.NewDB(context.Background(), cfg.Store.DatabaseURL, postgres.DefaultPoolConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(context.Background(), setup, cfg.Store.MigrationsDir); err != nil {
		t.Fatal(err)
	}
	if err := postgres.SeedUsers(context.Background(), setup, demoUsers); err != nil {
		t.Fatal(err)
	}
	if err := postgres.SeedProfiles(context.Background(), setup, demoProfiles); err != nil {
		t.Fatal(err)
	}
	_ = setup.Close()

	start := func() (*appRuntime, api) {
		t.Helper()
		app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(app.handler)
		t.Cleanup(func() { server.Close(); _ = app.close() })
		return app, api{t: t, base: server.URL, client: &http.Client{Timeout: 5 * time.Second}}
	}

	app1, a1 := start()
	waitReady(t, a1)
	_ = a1.pair(http.MethodPut, "likes", 1, 4)
	match := a1.pair(http.MethodPut, "likes", 4, 1)
	if match.MatchID == nil {
		t.Fatal("match was not created")
	}
	var before handler.ProfileResponse
	a1.call(http.MethodGet, "/v1/profiles/4", 4, "", 200, &before)
	edit := fmt.Sprintf(`{"expected_version":%d,"city":"Berlin","interests":["Chess"]}`, before.Version)
	var edited handler.ProfileResponse
	a1.call(http.MethodPut, "/v1/profiles/4", 4, edit, 200, &edited)

	// Закрываем первый backend перед созданием второго.
	_ = app1.close()

	// Новый экземпляр backend без migrate и без seed.
	_, a2 := start()
	waitReady(t, a2)
	got := a2.pair(http.MethodGet, "pairs", 1, 4)
	assertMatch(t, got, *match.MatchID)
	var afterRestart handler.ProfileResponse
	a2.call(http.MethodGet, "/v1/profiles/4", 4, "", 200, &afterRestart)
	if afterRestart.City != "Berlin" || afterRestart.Version != edited.Version {
		t.Fatalf("profile reset or lost after seedless restart: %+v", afterRestart)
	}
	// Повтор команды на новом экземпляре — no-op с тем же match_id.
	repeated := a2.pair(http.MethodPut, "likes", 1, 4)
	if repeated.TargetID != got.TargetID || repeated.Liked != got.Liked ||
		repeated.LikedBy != got.LikedBy || repeated.Mutual != got.Mutual ||
		repeated.Blocked != got.Blocked || repeated.MatchID == nil ||
		*repeated.MatchID != *got.MatchID {
		t.Fatalf("repeat after seedless restart: got %+v, want %+v", repeated, got)
	}
}
