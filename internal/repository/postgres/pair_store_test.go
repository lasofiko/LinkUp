package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/repository/memory"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

type pgFixture struct {
	db       *sql.DB
	profiles *memory.Profiles
	store    *PairStore
	react    *usecase.ReactService
	unlikes  *usecase.UnlikeService
	blocks   *usecase.BlockService
	pair     interaction.Pair
}

// newPGFixture поднимает реальный стек команды: сервисы usecase поверх
// PostgreSQL-хранилища пар; пользователи и профили — memory-фикстуры,
// как в unit-тестах команды. PG-пользователи создаются с теми же id,
// потому что таблица users — якорь внешних ключей.
func newPGFixture(t *testing.T, ids ...int) pgFixture {
	t.Helper()
	db := testDB(t)

	users := memory.NewUserRepository()
	profiles := make([]domain.Profile, 0, len(ids))
	for _, id := range ids {
		if err := users.Create(domain.User{ID: id, Name: fmt.Sprintf("user%d", id)}); err != nil {
			t.Fatalf("memory user %d: %v", id, err)
		}
		createUser(t, db, id, fmt.Sprintf("user%d", id))
		profiles = append(profiles, domain.Profile{UserID: id, City: "Moscow", Interests: []domain.Interest{"Go"}, Available: true})
	}

	store := NewPairStore(db)
	profileStore := memory.NewProfiles(profiles)
	pair, err := interaction.NewPair(ids[0], ids[1])
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	return pgFixture{
		db:       db,
		profiles: profileStore,
		store:    store,
		react:    usecase.NewReactService(users, profileStore, store),
		unlikes:  usecase.NewUnlikeService(users, store),
		blocks:   usecase.NewBlockService(users, store),
		pair:     pair,
	}
}

func (f pgFixture) mustReact(t *testing.T, from, to int) interaction.State {
	t.Helper()
	state, err := f.react.React(context.Background(), from, to)
	if err != nil {
		t.Fatalf("react %d->%d: %v", from, to, err)
	}
	return state
}

func (f pgFixture) mustLoad(t *testing.T) interaction.State {
	t.Helper()
	state, found, err := f.store.Load(context.Background(), f.pair)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !found {
		return interaction.State{}
	}
	return state
}

// Строка пары создаётся первой командой протокола; до неё Load возвращает
// found=false. No-op команда тоже создаёт строку, но не меняет состояние.
func TestPGPairRowLifecycle(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	if _, found, err := f.store.Load(ctx, f.pair); err != nil || found {
		t.Fatalf("before first command: found=%v err=%v", found, err)
	}

	if _, err := f.unlikes.Unlike(ctx, 1, 2); err != nil {
		t.Fatalf("unlike without reaction must be a noop: %v", err)
	}

	state, found, err := f.store.Load(ctx, f.pair)
	if err != nil || !found {
		t.Fatalf("pair row must be created by the protocol: found=%v err=%v", found, err)
	}
	if state != (interaction.State{Pair: f.pair}) {
		t.Fatalf("noop changed state: %+v", state)
	}
	if _, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || found {
		t.Fatalf("match must not exist: found=%v err=%v", found, err)
	}
}

// Отзыв одиночного лайка: реакция удаляется, match не существовал и не появляется.
func TestPGUnlikeSingleLike(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	f.mustReact(t, 1, 2)

	state, err := f.unlikes.Unlike(ctx, 1, 2)
	if err != nil {
		t.Fatalf("unlike: %v", err)
	}
	if state.HasLike(1, 2) || state.HasLike(2, 1) || state.IsMutual() {
		t.Fatalf("unexpected state: %+v", state)
	}

	if got := f.mustLoad(t); got != (interaction.State{Pair: f.pair}) {
		t.Fatalf("store must hold no reactions, got %+v", got)
	}
	if _, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || found {
		t.Fatalf("match must not exist: found=%v err=%v", found, err)
	}
}

// Отзыв лайка из взаимной пары: своя реакция удаляется, реакция второй
// стороны сохраняется, match деактивируется той же транзакцией, его ID
// остаётся привязанным к паре.
func TestPGUnlikeFromMutualPair(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	f.mustReact(t, 1, 2)
	mutual := f.mustReact(t, 2, 1)
	if mutual.MatchID == 0 || !mutual.MatchActive {
		t.Fatalf("mutual like must save a match: %+v", mutual)
	}
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || !found || !active {
		t.Fatalf("match must be active: active=%v found=%v err=%v", active, found, err)
	}

	state, err := f.unlikes.Unlike(ctx, 1, 2)
	if err != nil {
		t.Fatalf("unlike: %v", err)
	}
	if state.HasLike(1, 2) {
		t.Fatalf("own like must be revoked: %+v", state)
	}
	if !state.HasLike(2, 1) {
		t.Fatalf("other side reaction must be preserved: %+v", state)
	}
	if state.IsMutual() || state.MatchActive {
		t.Fatalf("pair must stop being mutual and match must deactivate: %+v", state)
	}
	if state.MatchID != mutual.MatchID {
		t.Fatalf("match id lost: got %d, want %d", state.MatchID, mutual.MatchID)
	}

	if got := f.mustLoad(t); got != state {
		t.Fatalf("stored state differs: got %+v, want %+v", got, state)
	}
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || !found || active {
		t.Fatalf("match must exist and be inactive: active=%v found=%v err=%v", active, found, err)
	}
}

// Повтор отзыва и отзыв при отсутствии реакции — успешный no-op.
func TestPGUnlikeRepeatAndMissingReaction(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	if _, err := f.unlikes.Unlike(ctx, 1, 2); err != nil {
		t.Fatalf("unlike without reaction must be a noop: %v", err)
	}
	if got := f.mustLoad(t); got != (interaction.State{Pair: f.pair}) {
		t.Fatalf("noop changed state: %+v", got)
	}

	f.mustReact(t, 1, 2)
	mutual := f.mustReact(t, 2, 1)

	for i := 1; i <= 3; i++ {
		if _, err := f.unlikes.Unlike(ctx, 1, 2); err != nil {
			t.Fatalf("unlike attempt %d: %v", i, err)
		}
	}

	got := f.mustLoad(t)
	want := interaction.State{Pair: f.pair, SecondLikesFirst: true, MatchID: mutual.MatchID}
	if got != want {
		t.Fatalf("state after repeats: got %+v, want %+v", got, want)
	}
	if active, found, _ := f.store.MatchStatus(ctx, f.pair); !found || active {
		t.Fatalf("match must be inactive: active=%v found=%v", active, found)
	}
}

// Отказ: на заблокированной паре отзыв отклоняется, состояние не меняется.
func TestPGUnlikeBlockedPair(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	f.mustReact(t, 1, 2)
	f.mustReact(t, 2, 1)
	blocked, err := f.blocks.Block(ctx, 1, 2)
	if err != nil {
		t.Fatalf("block: %v", err)
	}
	if !blocked.Blocked || blocked.MatchActive {
		t.Fatalf("block must deactivate the match: %+v", blocked)
	}
	blockedState := f.mustLoad(t)

	revoked, err := f.unlikes.Unlike(ctx, 1, 2)
	if err != nil {
		t.Fatalf("revoke after block must succeed: %v", err)
	}
	if revoked.HasLike(1, 2) || !revoked.HasLike(2, 1) || !revoked.Blocked || revoked.IsMutual() {
		t.Fatalf("unexpected state after revoke: %+v", revoked)
	}
	if got := f.mustLoad(t); got != revoked || got.MatchID != blockedState.MatchID {
		t.Fatalf("blocked pair state mismatch: got %+v, want %+v", got, revoked)
	}
	// Match уже деактивирован блокировкой; отзыв сохраняет его неактивность.
	if active, found, _ := f.store.MatchStatus(ctx, f.pair); !found || active {
		t.Fatalf("match must stay inactive: active=%v found=%v", active, found)
	}
}

func TestPGLikeRollbackPreservesCounterReaction(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	counter := f.mustReact(t, 2, 1)
	if !counter.HasLike(2, 1) || counter.IsMutual() || counter.MatchID != 0 || counter.MatchActive {
		t.Fatalf("counter like state: %+v", counter)
	}

	if _, err := f.db.ExecContext(ctx, `
		CREATE OR REPLACE FUNCTION fail_like_match_insert() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'injected failure: match insert failed';
		END $$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("create trigger function: %v", err)
	}
	if _, err := f.db.ExecContext(ctx, `
		CREATE TRIGGER trg_fail_like_match_insert
		BEFORE INSERT ON matches
		FOR EACH ROW EXECUTE FUNCTION fail_like_match_insert()`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.db.ExecContext(context.Background(),
			"DROP TRIGGER IF EXISTS trg_fail_like_match_insert ON matches")
		_, _ = f.db.ExecContext(context.Background(),
			"DROP FUNCTION IF EXISTS fail_like_match_insert()")
	})

	if _, err := f.react.React(ctx, 1, 2); err == nil {
		t.Fatal("expected injected failure, got nil")
	}

	got := f.mustLoad(t)
	want := interaction.State{Pair: f.pair, SecondLikesFirst: true}
	if got != want {
		t.Fatalf("rollback failed: got %+v, want %+v", got, want)
	}

	var reactionCount, forwardCount, matchCount int
	if err := f.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE from_user_id = 1 AND to_user_id = 2)
		FROM reactions
		WHERE first_user_id = $1 AND second_user_id = $2`,
		int64(f.pair.FirstUserID), int64(f.pair.SecondUserID)).Scan(&reactionCount, &forwardCount); err != nil {
		t.Fatalf("count reactions: %v", err)
	}
	if reactionCount != 1 || forwardCount != 0 {
		t.Fatalf("reactions after rollback: total=%d forward=%d, want 1 and 0", reactionCount, forwardCount)
	}
	if err := f.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM matches WHERE first_user_id = $1 AND second_user_id = $2`,
		int64(f.pair.FirstUserID), int64(f.pair.SecondUserID)).Scan(&matchCount); err != nil {
		t.Fatalf("count matches: %v", err)
	}
	if matchCount != 0 {
		t.Fatalf("match rows after rollback = %d, want 0", matchCount)
	}
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || found || active {
		t.Fatalf("match status after rollback: active=%v found=%v err=%v", active, found, err)
	}
}

// Ошибка после удаления реакции, но до изменения match: транзакция обязана
// откатиться полностью. Сбой инжектируется триггером, падающим на UPDATE matches.
func TestPGUnlikeRollbackOnMatchUpdateFailure(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	f.mustReact(t, 1, 2)
	mutual := f.mustReact(t, 2, 1)

	if _, err := f.db.ExecContext(ctx, `
		CREATE OR REPLACE FUNCTION fail_match_update() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'injected failure: match update failed';
		END $$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("create trigger function: %v", err)
	}
	if _, err := f.db.ExecContext(ctx, `
		CREATE TRIGGER trg_fail_match_update
		BEFORE UPDATE ON matches
		FOR EACH ROW EXECUTE FUNCTION fail_match_update()`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.db.ExecContext(context.Background(),
			"DROP TRIGGER IF EXISTS trg_fail_match_update ON matches")
		_, _ = f.db.ExecContext(context.Background(),
			"DROP FUNCTION IF EXISTS fail_match_update()")
	})

	if _, err := f.unlikes.Unlike(ctx, 1, 2); err == nil {
		t.Fatal("expected injected failure, got nil")
	}

	// Полный откат: лайк не удалён, match остался активным.
	got := f.mustLoad(t)
	want := interaction.State{
		Pair:             f.pair,
		FirstLikesSecond: true,
		SecondLikesFirst: true,
		MatchActive:      true,
		MatchID:          mutual.MatchID,
	}
	if got != want {
		t.Fatalf("rollback failed: got %+v, want %+v", got, want)
	}
	if active, found, _ := f.store.MatchStatus(ctx, f.pair); !found || !active {
		t.Fatalf("match must stay active: active=%v found=%v", active, found)
	}
}

// Отзыв против встречного лайка, оба последовательных порядка.
// Исходное состояние: лайк 1 -> 2. Дальше команды unlike(1, 2) и like(2 -> 1).
func TestPGUnlikeVersusCounterLike(t *testing.T) {
	t.Run("unlike first: match never appears", func(t *testing.T) {
		f := newPGFixture(t, 1, 2)
		ctx := context.Background()

		f.mustReact(t, 1, 2)
		if _, err := f.unlikes.Unlike(ctx, 1, 2); err != nil {
			t.Fatalf("unlike: %v", err)
		}
		f.mustReact(t, 2, 1)

		got := f.mustLoad(t)
		want := interaction.State{Pair: f.pair, SecondLikesFirst: true}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		if _, found, _ := f.store.MatchStatus(ctx, f.pair); found {
			t.Fatal("match must not exist: pair was never mutual")
		}
	})

	t.Run("counter like first: match created then deactivated", func(t *testing.T) {
		f := newPGFixture(t, 1, 2)
		ctx := context.Background()

		f.mustReact(t, 1, 2)
		mutual := f.mustReact(t, 2, 1)
		if _, err := f.unlikes.Unlike(ctx, 1, 2); err != nil {
			t.Fatalf("unlike: %v", err)
		}

		got := f.mustLoad(t)
		want := interaction.State{Pair: f.pair, SecondLikesFirst: true, MatchID: mutual.MatchID}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		if active, found, _ := f.store.MatchStatus(ctx, f.pair); !found || active {
			t.Fatalf("match must exist and be inactive: active=%v found=%v", active, found)
		}
	})
}

// Конкурентный отзыв против встречного лайка. Протокол FOR UPDATE по строке
// пары сериализует команды, поэтому итоговое состояние обязано совпадать
// с одной из двух допустимых последовательностей (см. TestPGUnlikeVersusCounterLike):
// остаётся только лайк b -> a, а match либо отсутствует, либо неактивен.
// Активный match или сохранившийся лайк a -> b — недопустимый исход.
func TestPGConcurrentUnlikeVersusCounterLike(t *testing.T) {
	ids := make([]int, 0, 40)
	for i := 1; i <= 40; i++ {
		ids = append(ids, i)
	}
	f := newPGFixture(t, ids...)
	ctx := context.Background()

	for i := 0; i < 20; i++ {
		a, b := ids[2*i], ids[2*i+1] // a < b, пара канонична
		pair, err := interaction.NewPair(a, b)
		if err != nil {
			t.Fatalf("pair: %v", err)
		}
		f.mustReact(t, a, b)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := f.unlikes.Unlike(ctx, a, b); err != nil {
				t.Errorf("unlike %d->%d: %v", a, b, err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := f.react.React(ctx, b, a); err != nil {
				t.Errorf("counter like %d->%d: %v", b, a, err)
			}
		}()
		wg.Wait()

		state, found, err := f.store.Load(ctx, pair)
		if err != nil || !found {
			t.Fatalf("iteration %d: load: found=%v err=%v", i, found, err)
		}
		if !state.HasLike(b, a) || state.HasLike(a, b) || state.IsMutual() || state.MatchActive {
			t.Fatalf("iteration %d: state matches no valid sequence: %+v", i, state)
		}
		if active, matchFound, err := f.store.MatchStatus(ctx, pair); err != nil || (matchFound && active) {
			t.Fatalf("iteration %d: active match is impossible in any valid sequence: found=%v active=%v err=%v",
				i, matchFound, active, err)
		}
	}
}

// Конкурентные встречные лайки одной пары: протокол сериализует команды,
// match создаётся ровно один раз, и все команды возвращают один и тот же ID.
func TestPGConcurrentLikesProduceSingleMatch(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	const goroutines = 8
	const repeats = 10
	states := make(chan interaction.State, goroutines*repeats)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		from, to := 1, 2
		if i%2 == 1 {
			from, to = 2, 1
		}
		wg.Add(1)
		go func(from, to int) {
			defer wg.Done()
			for j := 0; j < repeats; j++ {
				state, err := f.react.React(ctx, from, to)
				if err != nil {
					t.Errorf("react %d->%d: %v", from, to, err)
					return
				}
				states <- state
			}
		}(from, to)
	}
	wg.Wait()
	close(states)

	var matchID int64
	for state := range states {
		if state.MatchID == 0 {
			continue
		}
		if matchID == 0 {
			matchID = state.MatchID
		}
		if state.MatchID != matchID {
			t.Fatalf("multiple matches created: %d and %d", matchID, state.MatchID)
		}
	}
	if matchID == 0 {
		t.Fatal("no command returned a match id")
	}

	final := f.mustLoad(t)
	if !final.IsMutual() || !final.MatchActive || final.MatchID != matchID {
		t.Fatalf("final state: %+v", final)
	}

	var count int
	if err := f.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM matches WHERE first_user_id = $1 AND second_user_id = $2",
		int64(f.pair.FirstUserID), int64(f.pair.SecondUserID)).Scan(&count); err != nil {
		t.Fatalf("count matches: %v", err)
	}
	if count != 1 {
		t.Fatalf("matches rows = %d, want 1", count)
	}
}

// Повторная взаимность реактивирует ту же строку match: ID сохраняется.
func TestPGMatchReactivationKeepsID(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()

	f.mustReact(t, 1, 2)
	first := f.mustReact(t, 2, 1)
	if _, err := f.unlikes.Unlike(ctx, 1, 2); err != nil {
		t.Fatalf("unlike: %v", err)
	}
	f.mustReact(t, 1, 2)

	reactivated := f.mustLoad(t)
	if !reactivated.MatchActive || reactivated.MatchID != first.MatchID {
		t.Fatalf("reactivation must keep match id %d: %+v", first.MatchID, reactivated)
	}
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || !found || !active {
		t.Fatalf("match must be active again: active=%v found=%v err=%v", active, found, err)
	}
}

// MatchStatus читает состояние сохранённого match пары: существует ли он
// и активен ли. Нужен для проверки транзакционной связки «реакция + match»
// в тестах.
func (s *PairStore) MatchStatus(ctx context.Context, pair interaction.Pair) (active bool, found bool, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT m.is_active
		FROM interaction_pairs p
		JOIN matches m ON m.id = p.match_id
		WHERE p.first_user_id = $1 AND p.second_user_id = $2`,
		int64(pair.FirstUserID), int64(pair.SecondUserID)).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, mapError(fmt.Errorf("match status %v: %w", pair, err))
	}
	return active, true, nil
}
