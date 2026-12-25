package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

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
	got := f.mustLoad(t)
	if (got.MatchID != 0) != matchFound {
		t.Fatalf("match ID = %d, want match found = %v", got.MatchID, matchFound)
	}
	want.MatchID = got.MatchID
	if got != want || got.IsMutual() {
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
		if err := f.db.QueryRowContext(ctx, `SELECT b.created_at, m.updated_at
			FROM interaction_pairs b JOIN matches m USING (first_user_id, second_user_id)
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
	if _, err := f.store.Update(ctx, f.pair, func(interaction.State) (interaction.State, bool, error) {
		return stale, true, nil
	}); !errors.Is(err, usecase.ErrPairBlocked) {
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
	if err := f.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM reactions) + (SELECT count(*) FROM interaction_pairs) + (SELECT count(*) FROM matches)`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid commands created rows: count=%d err=%v", count, err)
	}
}

func TestPGBlockRollbackOnMatchUpdateFailure(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	f.mustReact(t, 1, 2)
	f.mustReact(t, 2, 1)
	before := f.mustLoad(t)
	if _, err := f.db.ExecContext(ctx, `CREATE OR REPLACE FUNCTION fail_block_match_update() RETURNS trigger AS $$
		BEGIN RAISE EXCEPTION 'injected block match failure'; END; $$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.db.ExecContext(context.Background(), "DROP TRIGGER IF EXISTS trg_fail_block_match_update ON matches")
		_, _ = f.db.ExecContext(context.Background(), "DROP FUNCTION IF EXISTS fail_block_match_update()")
	})
	if _, err := f.db.ExecContext(ctx, `CREATE TRIGGER trg_fail_block_match_update BEFORE UPDATE ON matches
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
	if err := f.db.QueryRowContext(ctx, "SELECT count(*) FROM interaction_pairs WHERE blocked").Scan(&count); err != nil || count != 0 {
		t.Fatalf("block row escaped rollback: count=%d err=%v", count, err)
	}
}

// Keep the first state change uncommitted while the second command waits
// on the same pair row. It must read the committed state after acquiring it.
func TestPGConcurrentLikeVersusBlockBothOrders(t *testing.T) {
	for _, name := range []string{"like first", "block first"} {
		t.Run(name, func(t *testing.T) {
			f := newPGFixture(t, 1, 2)
			f.mustReact(t, 1, 2)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := lockPair(ctx, tx, f.pair); err != nil {
				t.Fatal(err)
			}
			prev, _, err := loadState(ctx, tx, f.pair)
			if err != nil {
				t.Fatal(err)
			}
			next := prev
			blockFirst := name == "block first"
			next.Blocked = blockFirst
			next.SecondLikesFirst = !blockFirst
			if _, err := persistState(ctx, tx, prev, next); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				if blockFirst {
					_, err := f.react.React(ctx, 2, 1)
					done <- err
				} else {
					_, err := f.blocks.Block(ctx, 1, 2)
					done <- err
				}
			}()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				var waiting bool
				err := tx.QueryRowContext(ctx, `SELECT EXISTS (
					SELECT 1 FROM pg_locks
					WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
				)`).Scan(&waiting)
				if err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("second command finished before the first committed: %v", err)
				case <-ctx.Done():
					t.Fatal("second command did not wait for the pair lock")
				case <-ticker.C:
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if (blockFirst && !errors.Is(err, usecase.ErrPairBlocked)) || (!blockFirst && err != nil) {
					t.Fatalf("second command: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("second command did not finish")
			}
			assertPGBlocked(t, f, true, !blockFirst, !blockFirst)
		})
	}
}
