package postgres_test

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
)

func requireLinkupTestDatabaseURL(t *testing.T) string {
	t.Helper()

	dsn := os.Getenv("LINKUP_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set LINKUP_TEST_DATABASE_URL to run integration tests")
	}
	return dsn
}

func openTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dsn := requireLinkupTestDatabaseURL(t)

	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, dsn)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := postgres.Migrate(ctx, pool, "../../../migrations"); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	resetAndSeedUsers(t, pool, []domain.User{
		{ID: 1, Name: "User1"},
		{ID: 2, Name: "User2"},
		{ID: 3, Name: "User3"},
	})
	return pool
}

func resetAndSeedUsers(t *testing.T, pool *pgxpool.Pool, users []domain.User) {
	t.Helper()

	ctx := context.Background()
	_, err := pool.Exec(ctx, `TRUNCATE TABLE matches, pair_blocks, likes, users RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("truncate tables: %v", err)
	}
	if err := postgres.SeedUsers(ctx, pool, users); err != nil {
		t.Fatalf("seed users: %v", err)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()

	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func applyLike(t *testing.T, ctx context.Context, store *postgres.PairStore, actorID, targetID int) interaction.State {
	t.Helper()

	pair, err := interaction.NewPair(actorID, targetID)
	if err != nil {
		t.Fatalf("new pair (%d, %d): %v", actorID, targetID, err)
	}
	next, err := store.Update(ctx, pair, func(state interaction.State) (interaction.State, bool, error) {
		return interaction.ApplyLike(state, actorID, targetID)
	})
	if err != nil {
		t.Fatalf("update like %d -> %d: %v", actorID, targetID, err)
	}
	return next
}

func TestLike_FirstLike_MutualMatch_And_Idempotency(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()
	store := postgres.NewPairStore(pool)

	pair, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatalf("new pair: %v", err)
	}

	st := applyLike(t, ctx, store, 1, 2)
	if !st.HasLike(1, 2) || st.HasLike(2, 1) || st.IsMutual() || st.Blocked {
		t.Fatalf("unexpected state after first like: %+v", st)
	}
	if got := countRows(t, pool, `SELECT COUNT(*) FROM likes WHERE from_user_id = 1 AND to_user_id = 2`); got != 1 {
		t.Fatalf("expected 1 like row (1->2), got %d", got)
	}
	active, found, err := store.MatchStatus(ctx, pair)
	if err != nil {
		t.Fatalf("match status: %v", err)
	}
	if found || active {
		t.Fatalf("expected no active match before mutual like, found=%v active=%v", found, active)
	}

	stRepeat := applyLike(t, ctx, store, 1, 2)
	if !stRepeat.HasLike(1, 2) || stRepeat.HasLike(2, 1) || stRepeat.IsMutual() || stRepeat.Blocked {
		t.Fatalf("unexpected state after repeat like: %+v", stRepeat)
	}
	if got := countRows(t, pool, `SELECT COUNT(*) FROM likes WHERE from_user_id = 1 AND to_user_id = 2`); got != 1 {
		t.Fatalf("expected idempotent 1 like row (1->2), got %d", got)
	}

	stMutual := applyLike(t, ctx, store, 2, 1)
	if !stMutual.HasLike(1, 2) || !stMutual.HasLike(2, 1) || !stMutual.IsMutual() || stMutual.Blocked {
		t.Fatalf("unexpected state after mutual like: %+v", stMutual)
	}
	active, found, err = store.MatchStatus(ctx, pair)
	if err != nil {
		t.Fatalf("match status after mutual like: %v", err)
	}
	if !found || !active {
		t.Fatalf("expected active match after mutual like, found=%v active=%v", found, active)
	}
}

func TestLike_ConcurrentSimultaneousMutualLikes(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()
	store := postgres.NewPairStore(pool)

	pair, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatalf("new pair: %v", err)
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 4)

	runPair := func(actor, target int) {
		defer wg.Done()
		<-start
		for attempt := 0; attempt < 2; attempt++ {
			if _, err := store.Update(ctx, pair, func(state interaction.State) (interaction.State, bool, error) {
				return interaction.ApplyLike(state, actor, target)
			}); err != nil {
				errs <- err
				return
			}
		}
	}

	wg.Add(2)
	go runPair(1, 2)
	go runPair(2, 1)
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent like error: %v", err)
	}

	if got := countRows(t, pool, `SELECT COUNT(*) FROM likes WHERE (from_user_id = 1 AND to_user_id = 2) OR (from_user_id = 2 AND to_user_id = 1)`); got != 2 {
		t.Fatalf("expected exactly 2 directed likes, got %d", got)
	}
	active, found, err := store.MatchStatus(ctx, pair)
	if err != nil {
		t.Fatalf("match status: %v", err)
	}
	if !found || !active {
		t.Fatalf("expected exactly 1 active match row, found=%v active=%v", found, active)
	}
}

func TestLike_RollbackOnApplyErrorPreservesExistingReverseLike(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()
	store := postgres.NewPairStore(pool)

	if _, err := pool.Exec(ctx, `INSERT INTO likes (from_user_id, to_user_id) VALUES (2, 1)`); err != nil {
		t.Fatalf("seed reverse like: %v", err)
	}

	_, err := pool.Exec(ctx, `
		ALTER TABLE matches
		ADD CONSTRAINT chk_test_fail_match_write CHECK (false) NOT VALID
	`)
	if err != nil {
		t.Fatalf("add test constraint on matches: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `
			ALTER TABLE matches DROP CONSTRAINT IF EXISTS chk_test_fail_match_write
		`)
	})

	pair, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatalf("new pair: %v", err)
	}

	_, err = store.Update(ctx, pair, func(state interaction.State) (interaction.State, bool, error) {
		return interaction.ApplyLike(state, 1, 2)
	})
	if err == nil {
		t.Fatal("expected error when writing match after like insert, got nil")
	}

	if got := countRows(t, pool, `SELECT COUNT(*) FROM likes WHERE from_user_id = 1 AND to_user_id = 2`); got != 0 {
		t.Fatalf("expected rolled-back like (1->2) count 0, got %d", got)
	}
	if got := countRows(t, pool, `SELECT COUNT(*) FROM matches WHERE first_user_id = 1 AND second_user_id = 2`); got != 0 {
		t.Fatalf("expected no match row after rollback, got %d", got)
	}
	if got := countRows(t, pool, `SELECT COUNT(*) FROM likes WHERE from_user_id = 2 AND to_user_id = 1`); got != 1 {
		t.Fatalf("expected existing reverse like (2->1) to remain intact, got %d", got)
	}
}

func TestLike_PersistsAcrossPoolRestart(t *testing.T) {
	dsn := requireLinkupTestDatabaseURL(t)

	ctx := context.Background()
	pool1, err := postgres.NewPool(ctx, dsn)
	if err != nil {
		t.Fatalf("connect pool1: %v", err)
	}
	resetAndSeedUsers(t, pool1, []domain.User{{ID: 1, Name: "User1"}, {ID: 2, Name: "User2"}})

	store1 := postgres.NewPairStore(pool1)
	applyLike(t, ctx, store1, 1, 2)
	applyLike(t, ctx, store1, 2, 1)
	pool1.Close()

	pool2, err := postgres.NewPool(ctx, dsn)
	if err != nil {
		t.Fatalf("connect pool2 after restart: %v", err)
	}
	defer pool2.Close()

	pair, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatalf("new pair: %v", err)
	}

	store2 := postgres.NewPairStore(pool2)
	state, found, err := store2.Load(pair)
	if err != nil {
		t.Fatalf("Load after restart: %v", err)
	}
	if !found || !state.HasLike(1, 2) || !state.HasLike(2, 1) || !state.IsMutual() || state.Blocked {
		t.Fatalf("unexpected pair state after restart: %+v (found=%v)", state, found)
	}
}
