package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/profilemock"
	"github.com/lasofiko/LinkUp/internal/ranking"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
)

type acceptLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *acceptLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *acceptLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *acceptLog) hasError(id string, status int, code string) bool {
	for _, line := range strings.Split(l.String(), "\n") {
		var record struct {
			RequestID string `json:"request_id"`
			Status    int    `json:"status"`
			ErrorCode string `json:"error_code"`
		}
		if json.Unmarshal([]byte(line), &record) == nil && record.RequestID == id && record.Status == status && record.ErrorCode == code {
			return true
		}
	}
	return false
}

// countErrors возвращает число записей с данным status/code и request_id
// последней из них — нужно, чтобы отличить новую запись от уже
// существовавших в общем логе приёмки.
func (l *acceptLog) countErrors(status int, code string) (int, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var count int
	var lastID string
	for _, line := range strings.Split(l.buf.String(), "\n") {
		var record struct {
			RequestID string `json:"request_id"`
			Status    int    `json:"status"`
			ErrorCode string `json:"error_code"`
		}
		if json.Unmarshal([]byte(line), &record) == nil && record.Status == status && record.ErrorCode == code {
			count++
			lastID = record.RequestID
		}
	}
	return count, lastID
}

// waitNewError ждёт появления записи status/code, которой ещё не было
// на момент before, и возвращает её request_id. Handler может завершиться
// позже клиента, поэтому лог опрашивается.
func (l *acceptLog) waitNewError(t *testing.T, status int, code string, before int) string {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for {
		count, id := l.countErrors(status, code)
		if count > before {
			return id
		}
		if time.Now().After(until) {
			t.Fatalf("log has no new %d/%s record after %d existing ones", status, code, before)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type api struct {
	t      *testing.T
	base   string
	client *http.Client
}

func (a api) call(method, path string, actor int, body string, want int, result any) string {
	a.t.Helper()
	req, err := http.NewRequest(method, a.base+path, strings.NewReader(body))
	if err != nil {
		a.t.Fatal(err)
	}
	if actor != 0 {
		req.Header.Set(handler.DemoUserHeader, strconv.Itoa(actor))
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	id := resp.Header.Get(handler.RequestIDHeader)
	if resp.StatusCode != want || id == "" {
		a.t.Fatalf("%s %s actor=%d: status=%d want=%d request_id=%s body=%s", method, path, actor, resp.StatusCode, want, id, data)
	}
	if result != nil {
		if err := json.Unmarshal(data, result); err != nil {
			a.t.Fatalf("%s: %v", data, err)
		}
	}
	return id
}

func (a api) pair(method, route string, actor, target int) handler.PairResponse {
	a.t.Helper()
	var result handler.PairResponse
	a.call(method, fmt.Sprintf("/v1/me/%s/%d", route, target), actor, "", 200, &result)
	if result.TargetID != target {
		a.t.Fatalf("wrong pair: %+v", result)
	}
	return result
}

func (a api) failure(method, path string, actor int, body string, status int, code string) string {
	a.t.Helper()
	var result handler.ErrorResponse
	id := a.call(method, path, actor, body, status, &result)
	if result.Code != code {
		a.t.Fatalf("%s: %+v, want %s", path, result, code)
	}
	return id
}

func (a api) visible(actor, target int, want bool) {
	a.t.Helper()
	var result handler.DiscoveryResponse
	a.call(http.MethodGet, "/v1/me/discovery", actor, "", 200, &result)
	found := false
	for _, item := range result.Items {
		if item.UserID == target {
			found = true
		}
	}
	if found != want {
		a.t.Fatalf("discovery actor=%d target=%d visible=%v want=%v", actor, target, found, want)
	}
}

func assertMatch(t *testing.T, p handler.PairResponse, want string) {
	t.Helper()
	if !p.Mutual || p.Blocked || p.MatchID == nil || *p.MatchID != want || !p.Liked || !p.LikedBy {
		t.Fatalf("match: %+v, want %s", p, want)
	}
}

// An isolated schema means the acceptance never truncates an existing DB.
func acceptanceDB(t *testing.T) *url.URL {
	t.Helper()
	raw := os.Getenv("LINKUP_TEST_DATABASE_URL")
	if raw == "" {
		t.Fatal("LINKUP_TEST_DATABASE_URL is required for accept-mvp")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || !strings.HasSuffix(strings.TrimPrefix(u.Path, "/"), "_test") {
		t.Fatal("acceptance requires a PostgreSQL URL for a database ending in _test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := postgres.NewDB(ctx, raw, postgres.DefaultPoolConfig())
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("accept_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("cleanup acceptance schema: %v", err)
		}
		_ = db.Close()
	})
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	return u
}

func waitReady(t *testing.T, a api) {
	t.Helper()
	until := time.Now().Add(10 * time.Second)
	for {
		resp, err := a.client.Get(a.base + "/readyz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		if time.Now().After(until) {
			t.Fatal("backend did not recover readiness")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func waitNotReady(t *testing.T, a api) {
	t.Helper()
	until := time.Now().Add(6 * time.Second)
	for {
		resp, err := a.client.Get(a.base + "/ready")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 503 {
				return
			}
		}
		if time.Now().After(until) {
			t.Fatal("backend readiness snapshot did not expire")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func assertRetryableCommit(t *testing.T, a api, db *sql.DB, logs *acceptLog) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `
		CREATE FUNCTION fail_retryable_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'retry transaction' USING ERRCODE = '40001';
		END;
		$$
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE CONSTRAINT TRIGGER fail_retryable_commit AFTER INSERT ON reactions
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
		WHEN (NEW.from_user_id = 2 AND NEW.to_user_id = 5)
		EXECUTE FUNCTION fail_retryable_commit()
	`); err != nil {
		t.Fatal(err)
	}
	id := a.failure(http.MethodPut, "/v1/me/likes/5", 2, "", 503, "transaction_retryable")
	if !logs.hasError(id, 503, "transaction_retryable") {
		t.Fatalf("retryable COMMIT missing from request log: request_id=%s", id)
	}
	if got := a.pair(http.MethodGet, "pairs", 2, 5); got != (handler.PairResponse{TargetID: 5}) {
		t.Fatalf("retryable COMMIT changed pair: %+v", got)
	}
	if _, err := db.ExecContext(ctx, "DROP TRIGGER fail_retryable_commit ON reactions"); err != nil {
		t.Fatal(err)
	}
	if got := a.pair(http.MethodPut, "likes", 2, 5); !got.Liked {
		t.Fatalf("retry did not record the like: %+v", got)
	}
}

func assertUnconfirmedCommit(t *testing.T, a api, proxy *dbProxy, logs *acceptLog) {
	t.Helper()
	if !proxy.inspectResponses {
		t.Skip("COMMIT acknowledgement injection requires sslmode=disable")
	}
	proxy.dropCommitReply.Store(true)
	var response handler.ErrorResponse
	id := a.call(http.MethodPut, "/v1/me/blocks/4", 2, "", 503, &response)
	if proxy.dropCommitReply.Load() {
		t.Fatal("the proxy did not intercept a COMMIT acknowledgement")
	}
	if response.Code != "commit_unconfirmed" || response.Message != "commit outcome is unknown; check current state" {
		t.Fatalf("unconfirmed COMMIT response: %+v", response)
	}
	if !logs.hasError(id, 503, "commit_unconfirmed") {
		t.Fatalf("unconfirmed COMMIT missing from request log: request_id=%s", id)
	}
	if got := a.pair(http.MethodGet, "pairs", 2, 4); !got.Blocked {
		t.Fatalf("reread did not find the committed block: %+v", got)
	}
}

// Потеря подтверждения COMMIT одновременно с отменой запроса: COMMIT уже
// выполнен на сервере (прокси сбросил ответ), а клиент в этот момент
// отменяет запрос. Сервер обязан классифицировать исход как
// commit_unconfirmed (не retryable и не aborted), записать это в лог с
// request ID, а перечитывание состояния должно найти зафиксированную
// блокировку. Команда — Block: у неё нет чтения профиля в отдельной
// транзакции до COMMIT, иначе прокси потребил бы сброс на нём.
func assertUnconfirmedCommitCancel(t *testing.T, a api, proxy *dbProxy, logs *acceptLog) {
	t.Helper()
	if !proxy.inspectResponses {
		t.Skip("COMMIT acknowledgement injection requires sslmode=disable")
	}
	dropped := make(chan struct{})
	var once sync.Once
	proxy.mu.Lock()
	proxy.onCommitDropped = func() { once.Do(func() { close(dropped) }) }
	proxy.mu.Unlock()
	defer func() {
		proxy.mu.Lock()
		proxy.onCommitDropped = nil
		proxy.mu.Unlock()
	}()

	before, _ := logs.countErrors(503, "commit_unconfirmed")
	proxy.dropCommitReply.Store(true)

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, a.base+"/v1/me/blocks/4", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(handler.DemoUserHeader, "3")
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := a.client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	<-dropped // PostgreSQL зафиксировал COMMIT, ответ клиенту потерян
	cancel()  // одновременная отмена запроса вызывающей стороной
	<-done    // исход клиентской стороны недетерминирован: соединение разорвано

	id := logs.waitNewError(t, 503, "commit_unconfirmed", before)
	if !logs.hasError(id, 503, "commit_unconfirmed") {
		t.Fatalf("cancelled unconfirmed COMMIT missing from request log: request_id=%s", id)
	}
	if got := a.pair(http.MethodGet, "pairs", 3, 4); !got.Blocked {
		t.Fatalf("reread did not find the committed block: %+v", got)
	}
}

func TestPostgresRuntimeWithAcceptanceFixtures(t *testing.T) {
	if os.Getenv("LINKUP_ACCEPT_MVP") != "1" && os.Getenv("LINKUP_TEST_DATABASE_URL") == "" {
		t.Skip("set LINKUP_TEST_DATABASE_URL to run PostgreSQL fixture acceptance")
	}
	dbURL := acceptanceDB(t)
	setupDB, err := postgres.NewDB(context.Background(), dbURL.String(), postgres.DefaultPoolConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = setupDB.Close() }()
	if err := postgres.Migrate(context.Background(), setupDB, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	if err := postgres.SeedUsers(context.Background(), setupDB, demoUsers); err != nil {
		t.Fatal(err)
	}
	if err := postgres.SeedProfiles(context.Background(), setupDB, demoProfiles); err != nil {
		t.Fatal(err)
	}
	if err := postgres.SeedFixtures(context.Background(), setupDB); err != nil {
		t.Fatal(err)
	}

	profile := httptest.NewServer(profilemock.NewHandlerWithSource(postgres.NewProfileRepository(setupDB)))
	defer profile.Close()
	rpcServer := startRPC(t, "127.0.0.1:0", ranking.Service{})
	cfg := testConfig(t)
	cfg.Store.Backend = "postgres"
	cfg.Store.DatabaseURL = dbURL.String()
	cfg.ProfileBaseURL = profile.URL
	cfg.RankingAddress = rpcServer.Addr().String()
	cfg.RankingFallback = false
	app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.close() }()
	server := httptest.NewServer(app.handler)
	defer server.Close()
	a := api{t: t, base: server.URL, client: &http.Client{Timeout: 5 * time.Second}}
	waitReady(t, a)

	a.visible(postgres.FixtureSuitableID, postgres.FixtureEmptyPairID, true)
	fixtureLike := a.pair(http.MethodPut, "likes", postgres.FixtureSuitableID, postgres.FixtureEmptyPairID)
	if !fixtureLike.Liked || fixtureLike.LikedBy || fixtureLike.Mutual {
		t.Fatalf("fixture like: %+v", fixtureLike)
	}
	fixtureBlock := a.pair(http.MethodPut, "blocks", postgres.FixtureSuitableID, postgres.FixtureEmptyPairID)
	if !fixtureBlock.Blocked || !fixtureBlock.Liked || fixtureBlock.Mutual {
		t.Fatalf("fixture block: %+v", fixtureBlock)
	}
	demoLike := a.pair(http.MethodPut, "likes", 1, 2)
	if !demoLike.Liked || demoLike.LikedBy || demoLike.Mutual {
		t.Fatalf("demo like: %+v", demoLike)
	}
}

func TestAcceptMVP(t *testing.T) {
	if os.Getenv("LINKUP_ACCEPT_MVP") != "1" {
		t.Skip("run make accept-mvp for the mandatory PostgreSQL acceptance")
	}
	dbURL := acceptanceDB(t)
	// A real network failure to PostgreSQL, restricted to this test backend.
	port := dbURL.Port()
	if port == "" {
		port = "5432"
	}
	proxy := newDBProxy(t, net.JoinHostPort(dbURL.Hostname(), port), dbURL.Query().Get("sslmode") == "disable")
	dbURL.Host = proxy.listener.Addr().String()
	profile := httptest.NewServer(profilemock.NewHandler())
	defer profile.Close()
	rpcServer := startRPC(t, "127.0.0.1:0", ranking.Service{})
	rankingAddress := rpcServer.Addr().String()
	cfg := testConfig(t)
	cfg.Store.Backend = "postgres"
	cfg.Store.DatabaseURL = dbURL.String()
	cfg.Store.MigrationsDir = "../../migrations"
	cfg.ProfileBaseURL = profile.URL
	cfg.RankingAddress = rankingAddress
	cfg.RankingFallback = false
	// Миграции и демо-данные применяются отдельной командой до старта backend.
	setupDB, err := postgres.NewDB(context.Background(), cfg.Store.DatabaseURL, postgres.DefaultPoolConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = setupDB.Close() }()
	if err := postgres.Migrate(context.Background(), setupDB, cfg.Store.MigrationsDir); err != nil {
		t.Fatal(err)
	}
	if err := postgres.SeedUsers(context.Background(), setupDB, demoUsers); err != nil {
		t.Fatal(err)
	}
	if err := postgres.SeedProfiles(context.Background(), setupDB, demoProfiles); err != nil {
		t.Fatal(err)
	}
	logs := &acceptLog{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	start := func() (*appRuntime, *httptest.Server) {
		t.Helper()
		// Монитор готовности живёт до app.close() и не должен зависеть
		// от контекста конструирования: newApp сам ограничивает ожидание
		// БД бюджетом DBStartTimeout.
		app, err := newApp(context.Background(), cfg, logger)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(app.handler)
		t.Cleanup(func() {
			server.Close()
			_ = app.close()
		})
		return app, server
	}
	app, server := start()
	a := api{t: t, base: server.URL, client: &http.Client{Timeout: 5 * time.Second}}
	waitReady(t, a)
	assertRetryableCommit(t, a, setupDB, logs)
	t.Run("unconfirmed_commit", func(t *testing.T) {
		a := api{t: t, base: a.base, client: a.client}
		assertUnconfirmedCommit(t, a, proxy, logs)
	})
	t.Run("unconfirmed_commit_cancel", func(t *testing.T) {
		a := api{t: t, base: a.base, client: a.client}
		assertUnconfirmedCommitCancel(t, a, proxy, logs)
	})
	a.visible(1, 2, true)
	first := a.pair(http.MethodPut, "likes", 1, 2)
	if !first.Liked || first.Mutual || first.MatchID != nil {
		t.Fatalf("first like: %+v", first)
	}
	repeat := a.pair(http.MethodPut, "likes", 1, 2)
	if repeat != first {
		t.Fatalf("repeat changed state: %+v", repeat)
	}
	other := a.pair(http.MethodPut, "likes", 2, 1)
	if other.MatchID == nil {
		t.Fatal("reciprocal like did not create match")
	}
	matchID := *other.MatchID
	assertMatch(t, a.pair(http.MethodGet, "pairs", 1, 2), matchID)
	assertMatch(t, a.pair(http.MethodGet, "pairs", 2, 1), matchID)
	a.visible(1, 2, false)
	a.visible(2, 1, false)
	removed := a.pair(http.MethodDelete, "likes", 1, 2)
	if removed.Liked || !removed.LikedBy || removed.Mutual || removed.MatchID != nil {
		t.Fatalf("unlike: %+v", removed)
	}
	a.visible(1, 2, true)
	assertMatch(t, a.pair(http.MethodPut, "likes", 1, 2), matchID)
	blocked := a.pair(http.MethodPut, "blocks", 2, 1)
	if !blocked.Blocked || !blocked.Liked || !blocked.LikedBy || blocked.Mutual || blocked.MatchID != nil {
		t.Fatalf("block: %+v", blocked)
	}
	a.visible(1, 2, false)
	a.visible(2, 1, false)
	revokedAfterBlock := a.pair(http.MethodDelete, "likes", 1, 2)
	if !revokedAfterBlock.Blocked || revokedAfterBlock.Liked || !revokedAfterBlock.LikedBy || revokedAfterBlock.Mutual {
		t.Fatalf("revoke after block: %+v", revokedAfterBlock)
	}
	// Stale card: the recipient blocks after the card is obtained.
	a.visible(4, 5, true)
	if got := a.pair(http.MethodPut, "blocks", 5, 4); got != (handler.PairResponse{TargetID: 4, Blocked: true}) {
		t.Fatalf("stale block: %+v", got)
	}
	wantBlocked := handler.PairResponse{TargetID: 5, Blocked: true}
	if got := a.pair(http.MethodGet, "pairs", 4, 5); got != wantBlocked {
		t.Fatalf("pair before stale like: %+v", got)
	}
	a.failure(http.MethodPut, "/v1/me/likes/5", 4, "", 403, "pair_blocked")
	if got := a.pair(http.MethodGet, "pairs", 4, 5); got != wantBlocked {
		t.Fatalf("stale like changed pair: %+v", got)
	}
	a.visible(4, 5, false)
	a.visible(5, 4, false)
	// Profile version is read from API, not assumed.
	var before, after handler.ProfileResponse
	a.call(http.MethodGet, "/v1/profiles/4", 4, "", 200, &before)
	edit := fmt.Sprintf(`{"expected_version":%d,"city":"Berlin","interests":["Chess"]}`, before.Version)
	a.call(http.MethodPut, "/v1/profiles/4", 4, edit, 200, &after)
	if after.Version != before.Version+1 || after.City != "Berlin" {
		t.Fatalf("profile edit: %+v", after)
	}
	a.failure(http.MethodPut, "/v1/profiles/4", 4, edit, 409, "version_conflict")
	// Actual DB connection failure and recovery, with correlation via request ID.
	proxy.setOnline(false)
	// SQL-отказ до обновления снимка readiness: снимок ещё говорит ready,
	// команда доезжает до БД и честно возвращает свой SQL-код
	// (transaction_retryable), а не not_ready из admission.
	sqlIncidentID := a.failure(http.MethodPut, "/v1/me/likes/5", 3, "", 503, "transaction_retryable")
	if !logs.hasError(sqlIncidentID, 503, "transaction_retryable") {
		t.Fatalf("pre-snapshot SQL failure missing from request log: request_id=%s", sqlIncidentID)
	}
	waitNotReady(t, a)
	readinessID := a.failure(http.MethodGet, "/readyz", 0, "", 503, "not_ready")
	incidentID := a.failure(http.MethodPut, "/v1/me/likes/5", 1, "", 503, "not_ready")
	a.call(http.MethodGet, "/livez", 0, "", 200, nil)
	if readinessID == incidentID || !logs.hasError(readinessID, 503, "not_ready") {
		t.Fatalf("readiness response missing distinct log record: readiness_id=%s request_id=%s", readinessID, incidentID)
	}
	if !logs.hasError(incidentID, 503, "not_ready") {
		t.Fatal("incident missing from request log")
	}
	t.Logf("DB incident: HTTP 503 not_ready request_id=%s, readiness 503 not_ready request_id=%s", incidentID, readinessID)
	proxy.setOnline(true)
	waitReady(t, a)
	if got := a.pair(http.MethodGet, "pairs", 1, 5); got.Liked || got.LikedBy {
		t.Fatal("DB outage changed pair")
	}
	// Actual ranking listener failure and restart.
	if err := rpcServer.Close(); err != nil {
		t.Fatal(err)
	}
	waitNotReady(t, a)
	a.failure(http.MethodGet, "/readyz", 0, "", 503, "not_ready")
	a.failure(http.MethodGet, "/v1/me/discovery", 1, "", 503, "not_ready")
	_ = startRPC(t, rankingAddress, ranking.Service{})
	waitReady(t, a)
	// Recreate backend with the same real database; no state reset.
	server.Close()
	_ = app.close()
	_, server = start()
	a.base = server.URL
	waitReady(t, a)
	// Перед перезапуском отзыв после блока удалил реакцию 1->2, поэтому
	// восстановленное состояние: blocked, liked=false, liked_by=true.
	if got := a.pair(http.MethodGet, "pairs", 1, 2); !got.Blocked || got.Liked || !got.LikedBy || got.Mutual {
		t.Fatalf("pair lost after restart: %+v", got)
	}
	var saved handler.ProfileResponse
	a.call(http.MethodGet, "/v1/profiles/4", 4, "", 200, &saved)
	if saved.Version != after.Version || saved.City != after.City {
		t.Fatalf("profile lost after restart: %+v", saved)
	}
	// Verify the match is a single historical row, not a duplicate after repeat.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var count int
	var active bool
	var storedMatchID string
	if err := setupDB.QueryRowContext(ctx, `
		SELECT count(*), COALESCE(bool_or(is_active), false), COALESCE(min(id)::text, '')
		FROM matches WHERE first_user_id = 1 AND second_user_id = 2
	`).Scan(&count, &active, &storedMatchID); err != nil || count != 1 || active || storedMatchID != matchID {
		t.Fatalf("match rows=%d active=%v stored id=%q API id=%q err=%v", count, active, storedMatchID, matchID, err)
	}
	t.Logf("MVP complete: match=%s, profile version=%d", matchID, saved.Version)
}
