package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/matching"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

// Check the real discovery HTTP pipeline, including middleware and the PG store.
func assertPGDiscovery(t *testing.T, f pgFixture, actor, target int, wantVisible bool) {
	t.Helper()
	discovery := usecase.NewPairDiscoveryService(matching.NewDiscoveryService(f.profiles), f.store)
	h := handler.IdentityMiddleware(handler.DiscoveryHandler(discovery))
	req := httptest.NewRequest(http.MethodGet, "/v1/me/discovery", nil)
	req.Header.Set(handler.DemoUserHeader, strconv.Itoa(actor))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var response handler.DiscoveryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || response.Items == nil {
		t.Fatalf("discovery for %d: status=%d body=%s err=%v", actor, w.Code, w.Body.String(), err)
	}
	visible := false
	for _, item := range response.Items {
		if item.UserID == target {
			visible = true
		}
	}
	if visible != wantVisible {
		t.Fatalf("discovery for %d: target %d visible=%v, want %v", actor, target, visible, wantVisible)
	}
}

func assertPGBlocked(t *testing.T, f pgFixture, firstLike, secondLike, matchFound bool) {
	t.Helper()
	ctx := context.Background()
	want := interaction.State{Pair: f.pair, FirstLikesSecond: firstLike, SecondLikesFirst: secondLike, Blocked: true}
	if got := f.mustLoad(t); got != want || got.IsMutual() {
		t.Fatalf("blocked state=%+v, want %+v", got, want)
	}
	active, found, err := f.store.MatchStatus(ctx, f.pair)
	if err != nil || active || found != matchFound {
		t.Fatalf("match found=%v active=%v err=%v, want found=%v inactive", found, active, err, matchFound)
	}
	for _, direction := range [][2]int{{1, 2}, {2, 1}} {
		if _, err := f.react.React(ctx, direction[0], direction[1]); !errors.Is(err, usecase.ErrPairBlocked) {
			t.Fatalf("like after committed block: %v", err)
		}
		assertPGDiscovery(t, f, direction[0], direction[1], false)
	}
	if got := f.mustLoad(t); got != want {
		t.Fatalf("rejected likes changed state: %+v", got)
	}
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || active || found != matchFound {
		t.Fatalf("rejected likes changed match: found=%v active=%v err=%v", found, active, err)
	}
}

func TestPGBlockBeforeMutuality(t *testing.T) {
	for _, firstLike := range []bool{false, true} {
		t.Run(strconv.FormatBool(firstLike), func(t *testing.T) {
			f := newPGFixture(t, 1, 2)
			assertPGDiscovery(t, f, 1, 2, true)
			assertPGDiscovery(t, f, 2, 1, true)
			if firstLike {
				f.mustReact(t, 1, 2)
				assertPGDiscovery(t, f, 2, 1, true)
			}
			state, err := f.blocks.Block(context.Background(), 2, 1)
			if err != nil || !state.Blocked || state.IsMutual() {
				t.Fatalf("block: %+v, %v", state, err)
			}
			assertPGBlocked(t, f, firstLike, false, false)
		})
	}
}

func TestPGBlockAfterMutualityAndRepeat(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	f.mustReact(t, 1, 2)
	f.mustReact(t, 2, 1)
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || !found || !active {
		t.Fatalf("expected active match: %v %v %v", active, found, err)
	}
	state, err := f.blocks.Block(ctx, 1, 2)
	if err != nil || state.IsMutual() || !state.Blocked {
		t.Fatalf("block: %+v, %v", state, err)
	}
	assertPGBlocked(t, f, true, true, true)
	// A repeated block must not touch the stored timestamps or add a row.
	readTimes := func() (time.Time, time.Time) {
		t.Helper()
		var created, updated time.Time
		if err := f.pool.QueryRow(ctx, `SELECT b.created_at, m.updated_at
			FROM pair_blocks b JOIN matches m USING (first_user_id, second_user_id)
			WHERE b.first_user_id = 1 AND b.second_user_id = 2`).Scan(&created, &updated); err != nil {
			t.Fatal(err)
		}
		return created, updated
	}
	created, updated := readTimes()
	for _, ids := range [][2]int{{1, 2}, {2, 1}} {
		if repeated, err := f.blocks.Block(ctx, ids[0], ids[1]); err != nil || repeated != state {
			t.Fatalf("repeat: %+v, %v", repeated, err)
		}
	}
	createdAfter, updatedAfter := readTimes()
	if !created.Equal(createdAfter) || !updated.Equal(updatedAfter) {
		t.Fatal("repeat modified block or match")
	}
	// A stale low-level save must not bypass the committed block either.
	stale := interaction.State{Pair: f.pair, FirstLikesSecond: true, SecondLikesFirst: true}
	if err := f.store.Save(stale); !errors.Is(err, usecase.ErrPairBlocked) {
		t.Fatalf("stale save: %v", err)
	}
	assertPGBlocked(t, f, true, true, true)
}

func TestPGBlockInvalidInput(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	for _, tc := range []struct {
		actor, target int
		want          error
	}{
		{0, 2, usecase.ErrInvalidBlockID}, {1, -2, usecase.ErrInvalidBlockID},
		{1, 1, interaction.ErrSameUser}, {3, 2, domain.ErrUserNotFound}, {1, 3, domain.ErrUserNotFound},
	} {
		if state, err := f.blocks.Block(ctx, tc.actor, tc.target); !errors.Is(err, tc.want) || state != (interaction.State{}) {
			t.Fatalf("Block(%d,%d)=%+v,%v; want %v", tc.actor, tc.target, state, err, tc.want)
		}
	}
	for _, pair := range []interaction.Pair{{}, {FirstUserID: 2, SecondUserID: 1}, {FirstUserID: 1, SecondUserID: 1}} {
		if _, err := f.store.Block(ctx, pair); !errors.Is(err, interaction.ErrInvalidPair) {
			t.Fatalf("invalid storage pair %+v: %v", pair, err)
		}
	}
	var count int
	if err := f.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM likes) + (SELECT count(*) FROM pair_blocks) + (SELECT count(*) FROM matches)`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid commands created rows: count=%d err=%v", count, err)
	}
}

func TestPGBlockRollbackOnMatchUpdateFailure(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	f.mustReact(t, 1, 2)
	f.mustReact(t, 2, 1)
	before := f.mustLoad(t)
	if _, err := f.pool.Exec(ctx, `CREATE OR REPLACE FUNCTION fail_block_match_update() RETURNS trigger AS $$
		BEGIN RAISE EXCEPTION 'injected block match failure'; END; $$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), "DROP TRIGGER IF EXISTS trg_fail_block_match_update ON matches")
		_, _ = f.pool.Exec(context.Background(), "DROP FUNCTION IF EXISTS fail_block_match_update()")
	})
	if _, err := f.pool.Exec(ctx, `CREATE TRIGGER trg_fail_block_match_update BEFORE UPDATE ON matches
		FOR EACH ROW EXECUTE FUNCTION fail_block_match_update()`); err != nil {
		t.Fatal(err)
	}
	state, err := f.blocks.Block(ctx, 1, 2)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "P0001" || state != (interaction.State{}) {
		t.Fatalf("expected injected SQL error: %+v, %v", state, err)
	}
	if got := f.mustLoad(t); got != before || !got.IsMutual() {
		t.Fatalf("rollback did not restore likes and block: %+v want %+v", got, before)
	}
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || !active || !found {
		t.Fatalf("rollback did not preserve active match: %v %v %v", active, found, err)
	}
	var count int
	if err := f.pool.QueryRow(ctx, "SELECT count(*) FROM pair_blocks").Scan(&count); err != nil || count != 0 {
		t.Fatalf("block row escaped rollback: count=%d err=%v", count, err)
	}
}

// Pause the first command only after PostgreSQL has acquired its pair lock.
// The other command runs on another connection and actually waits in PostgreSQL.
type barrierDB struct {
	pairDB
	locked  chan struct{}
	release <-chan struct{}
}

func (b barrierDB) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := b.pairDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &barrierTx{Tx: tx, locked: b.locked, release: b.release}, nil
}

type barrierTx struct {
	pgx.Tx
	locked  chan struct{}
	release <-chan struct{}
}

func (b *barrierTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := b.Tx.Exec(ctx, sql, args...)
	if err != nil || sql != pairLockSQL {
		return tag, err
	}
	close(b.locked)
	select {
	case <-b.release:
		return tag, nil
	case <-ctx.Done():
		return tag, ctx.Err()
	}
}

func awaitPGPairLock(t *testing.T, ctx context.Context, f pgFixture, pid uint32) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := f.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE pid = $1 AND locktype = 'advisory' AND NOT granted)`, int32(pid)).Scan(&waiting); err != nil {
			t.Fatalf("observe second connection: %v", err)
		}
		if waiting {
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("second connection never waited for the pair lock")
		}
	}
}

func TestPGConcurrentLikeVersusBlockBothOrders(t *testing.T) {
	for _, blockFirst := range []bool{true, false} {
		name := "like first"
		if blockFirst {
			name = "block first"
		}
		t.Run(name, func(t *testing.T) {
			f := newPGFixture(t, 1, 2)
			f.mustReact(t, 1, 2)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			first, err := f.pool.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Release()
			second, err := f.pool.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer second.Release()
			secondPID := second.Conn().PgConn().PID()
			if first.Conn().PgConn().PID() == secondPID {
				t.Fatal("commands must use distinct PostgreSQL connections")
			}
			locked, release := make(chan struct{}), make(chan struct{})
			firstStore := &PairStore{db: barrierDB{pairDB: first, locked: locked, release: release}}
			secondStore := &PairStore{db: second}
			like := func(store *PairStore) (interaction.State, error) {
				return usecase.NewReactService(f.users, f.profiles, store).React(ctx, 2, 1)
			}
			block := func(store *PairStore) (interaction.State, error) {
				return usecase.NewBlockService(f.users, store).Block(ctx, 1, 2)
			}
			type result struct {
				state interaction.State
				err   error
			}
			firstResult, secondResult := make(chan result, 1), make(chan result, 1)
			var wg sync.WaitGroup
			// Cancel and join goroutines before releasing the connections on failure.
			defer func() {
				cancel()
				wg.Wait()
			}()
			start := func(store *PairStore, command func(*PairStore) (interaction.State, error), out chan<- result) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					state, err := command(store)
					out <- result{state: state, err: err}
				}()
			}
			firstCommand, secondCommand := like, block
			if blockFirst {
				firstCommand, secondCommand = block, like
			}
			start(firstStore, firstCommand, firstResult)
			select {
			case <-locked:
			case got := <-firstResult:
				t.Fatalf("first command ended before barrier: %+v", got)
			case <-ctx.Done():
				t.Fatal("first command did not acquire pair lock")
			}
			start(secondStore, secondCommand, secondResult)
			awaitPGPairLock(t, ctx, f, secondPID)
			close(release)
			read := func(out <-chan result) result {
				t.Helper()
				select {
				case got := <-out:
					return got
				case <-ctx.Done():
					t.Fatal("command did not finish")
					return result{}
				}
			}
			a, b := read(firstResult), read(secondResult)
			if blockFirst {
				if a.err != nil || !a.state.Blocked || !errors.Is(b.err, usecase.ErrPairBlocked) {
					t.Fatalf("block first: %+v; like second: %+v", a, b)
				}
				assertPGBlocked(t, f, true, false, false)
			} else {
				if a.err != nil || !a.state.IsMutual() || b.err != nil || !b.state.Blocked || b.state.IsMutual() {
					t.Fatalf("like first: %+v; block second: %+v", a, b)
				}
				assertPGBlocked(t, f, true, true, true)
			}
		})
	}
}
