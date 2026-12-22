package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/matching"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

func TestSeedFixtures(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if err := SeedFixtures(ctx, db); err != nil {
		t.Fatalf("seed fixtures: %v", err)
	}
	store := NewPairStore(db)
	anchor := FixtureSuitableID
	emptyPair, _ := interaction.NewPair(anchor, FixtureEmptyPairID)
	for _, users := range [][2]int{{anchor, FixtureEmptyPairID}, {FixtureEmptyPairID, anchor}} {
		if _, err := store.Update(ctx, emptyPair, func(state interaction.State) (interaction.State, bool, error) {
			return interaction.ApplyLike(state, users[0], users[1])
		}); err != nil {
			t.Fatalf("like fixture pair: %v", err)
		}
	}
	if _, err := store.Block(ctx, emptyPair); err != nil {
		t.Fatalf("block fixture pair: %v", err)
	}
	otherPair, _ := interaction.NewPair(FixtureEmptyPairID, FixtureSingleLikeID)
	if _, err := store.Block(ctx, otherPair); err != nil {
		t.Fatalf("block pair outside the replay: %v", err)
	}
	// Replaying the demo must restore only the preconfigured fixture pairs.
	if err := SeedFixtures(ctx, db); err != nil {
		t.Fatalf("repeat seed fixtures: %v", err)
	}

	// Отсутствие реакций: пара зарегистрирована, реакций нет.
	state, found, err := store.Load(ctx, emptyPair)
	if err != nil || !found || state.HasLike(anchor, FixtureEmptyPairID) || state.HasLike(FixtureEmptyPairID, anchor) || state.Blocked || state.MatchID != 0 {
		t.Fatalf("empty pair: found=%v state=%+v err=%v", found, state, err)
	}
	state, found, err = store.Load(ctx, otherPair)
	if err != nil || !found || !state.Blocked {
		t.Fatalf("unrelated pair was reset: found=%v state=%+v err=%v", found, state, err)
	}

	// Одиночный лайк 104 -> 101.
	singlePair, _ := interaction.NewPair(anchor, FixtureSingleLikeID)
	state, found, err = store.Load(ctx, singlePair)
	if err != nil || !found || state.HasLike(anchor, FixtureSingleLikeID) || !state.HasLike(FixtureSingleLikeID, anchor) || state.MatchID != 0 {
		t.Fatalf("single like: found=%v state=%+v err=%v", found, state, err)
	}

	// Активный match 101 <-> 105.
	matchPair, _ := interaction.NewPair(anchor, FixtureMatchedID)
	state, found, err = store.Load(ctx, matchPair)
	if err != nil || !found || !state.IsMutual() || !state.MatchActive || state.MatchID == 0 {
		t.Fatalf("active match: found=%v state=%+v err=%v", found, state, err)
	}

	// Блокировка 101 <-> 106.
	blockedPair, _ := interaction.NewPair(anchor, FixtureBlockedID)
	state, found, err = store.Load(ctx, blockedPair)
	if err != nil || !found || !state.Blocked || state.IsMutual() {
		t.Fatalf("blocked pair: found=%v state=%+v err=%v", found, state, err)
	}

	// Подходящий и исключаемые профили в discovery.
	profiles := NewProfileRepository(db)
	discovery := usecase.NewPairDiscoveryService(matching.NewDiscoveryService(profiles), store)
	candidates, err := discovery.Discover(ctx, anchor)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	ids := make(map[int]bool, len(candidates))
	for _, p := range candidates {
		ids[p.UserID] = true
	}
	// Исключаемы: недоступный 102, взаимный match 105, заблокированный 106.
	for _, excluded := range []int{FixtureUnavailableID, FixtureMatchedID, FixtureBlockedID} {
		if ids[excluded] {
			t.Fatalf("profile %d must be excluded from discovery: %v", excluded, ids)
		}
	}
	// Подходящий 103 (без реакций) и 104 (входящий лайк — можно ответить) присутствуют.
	for _, included := range []int{FixtureEmptyPairID, FixtureSingleLikeID} {
		if !ids[included] {
			t.Fatalf("profile %d must be visible in discovery: %v", included, ids)
		}
	}
}

func TestCheckSchemaAndRedact(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA empty_schema"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, "DROP SCHEMA IF EXISTS empty_schema CASCADE") })

	emptyDB, err := OpenDB(testDatabaseURL()+"&search_path=empty_schema", DefaultPoolConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = emptyDB.Close() }()

	if err := emptyDB.PingContext(ctx); err != nil {
		t.Fatalf("ping must succeed on empty schema: %v", err)
	}
	if err := CheckSchema(ctx, emptyDB); !errors.Is(err, ErrSchemaMissing) {
		t.Fatalf("expected ErrSchemaMissing, got %v", err)
	}

	dsn := "postgres://user:super-secret-pass@db.internal:5432/linkup?sslmode=disable"
	if got := RedactDSN(dsn); strings.Contains(got, "super-secret-pass") || !strings.Contains(got, "user@db.internal:5432") {
		t.Fatalf("RedactDSN leaked secret or broke host: %q", got)
	}
	keywordDSN := "host=db.internal port=5432 user=u password='kw secret' dbname=linkup"
	if got := RedactDSN(keywordDSN); strings.Contains(got, "kw secret") || !strings.Contains(got, "password=[REDACTED]") {
		t.Fatalf("RedactDSN keyword DSN leaked secret: %q", got)
	}
	if _, err := OpenDB(dsn, PoolConfig{}); err == nil || strings.Contains(err.Error(), "super-secret-pass") {
		t.Fatalf("pool validation error leaked secret: %v", err)
	}
}
