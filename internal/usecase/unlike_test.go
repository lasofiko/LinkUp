package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/repository/memory"
)

func unlikeFixture(t *testing.T) (*ReactService, *UnlikeService, *BlockService, *memory.PairStore) {
	t.Helper()
	users := memory.NewUserRepository()
	for _, id := range []int{1, 2} {
		if err := users.Create(domain.User{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	profiles := memory.NewProfiles([]domain.Profile{{UserID: 1, Available: true}, {UserID: 2, Available: true}})
	store := memory.NewPairStore()
	return NewReactService(users, profiles, store), NewUnlikeService(users, store), NewBlockService(users, store), store
}

func TestUnlikeSingleLike(t *testing.T) {
	react, unlikes, _, store := unlikeFixture(t)
	ctx := context.Background()

	if _, err := react.React(ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	state, err := unlikes.Unlike(ctx, 1, 2)
	if err != nil {
		t.Fatalf("unlike: %v", err)
	}
	if state.HasLike(1, 2) || state.HasLike(2, 1) || state.IsMutual() {
		t.Fatalf("unexpected state: %+v", state)
	}

	pair, _ := interaction.NewPair(1, 2)
	got, found, err := store.Load(ctx, pair)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// memory-store сохраняет «пустое» состояние с канонической парой,
	// PG-store не хранит строк вообще — семантика одинаковая: реакций нет.
	if found && got != (interaction.State{Pair: pair}) {
		t.Fatalf("store must hold no reactions: %+v", got)
	}
}

func TestUnlikeFromMutualPair(t *testing.T) {
	react, unlikes, _, store := unlikeFixture(t)
	ctx := context.Background()

	for _, ids := range [][2]int{{1, 2}, {2, 1}} {
		if _, err := react.React(ctx, ids[0], ids[1]); err != nil {
			t.Fatal(err)
		}
	}

	state, err := unlikes.Unlike(ctx, 1, 2)
	if err != nil {
		t.Fatalf("unlike: %v", err)
	}
	if state.HasLike(1, 2) {
		t.Fatalf("own like must be revoked: %+v", state)
	}
	if !state.HasLike(2, 1) {
		t.Fatalf("other side reaction must be preserved: %+v", state)
	}
	if state.IsMutual() {
		t.Fatalf("pair must stop being mutual: %+v", state)
	}

	pair, _ := interaction.NewPair(1, 2)
	stored, found, err := store.Load(ctx, pair)
	if err != nil || !found || stored != state {
		t.Fatalf("stored: %+v, found=%v, err=%v", stored, found, err)
	}
}

func TestUnlikeRepeatAndMissingReaction(t *testing.T) {
	react, unlikes, _, _ := unlikeFixture(t)
	ctx := context.Background()

	// Отзыв при отсутствии реакции — успешный no-op.
	if _, err := unlikes.Unlike(ctx, 1, 2); err != nil {
		t.Fatalf("unlike without reaction must be a noop: %v", err)
	}

	for _, ids := range [][2]int{{1, 2}, {2, 1}} {
		if _, err := react.React(ctx, ids[0], ids[1]); err != nil {
			t.Fatal(err)
		}
	}

	// Повторные отзывы успешны и не дают лишнего эффекта.
	var state interaction.State
	for i := 1; i <= 3; i++ {
		next, err := unlikes.Unlike(ctx, 1, 2)
		if err != nil {
			t.Fatalf("unlike attempt %d: %v", i, err)
		}
		state = next
	}
	pair, _ := interaction.NewPair(1, 2)
	want := interaction.State{Pair: pair, SecondLikesFirst: true}
	if state != want {
		t.Fatalf("state after repeats: got %+v, want %+v", state, want)
	}
}

func TestUnlikeAfterBlockAllowed(t *testing.T) {
	react, unlikes, blocks, store := unlikeFixture(t)
	ctx := context.Background()

	for _, ids := range [][2]int{{1, 2}, {2, 1}} {
		if _, err := react.React(ctx, ids[0], ids[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := blocks.Block(ctx, 1, 2); err != nil {
		t.Fatalf("block: %v", err)
	}

	// Отзыв после блока разрешён: своя реакция удалена, чужая и блок остаются.
	revoked, err := unlikes.Unlike(ctx, 1, 2)
	if err != nil {
		t.Fatalf("revoke after block: %v", err)
	}
	if revoked.HasLike(1, 2) || !revoked.HasLike(2, 1) || !revoked.Blocked || revoked.IsMutual() {
		t.Fatalf("unexpected revoked state: %+v", revoked)
	}

	// Повторный отзыв без своей реакции — успешный no-op.
	if again, err := unlikes.Unlike(ctx, 1, 2); err != nil || again != revoked {
		t.Fatalf("repeat after block: %+v, %v", again, err)
	}

	pair, _ := interaction.NewPair(1, 2)
	stored, found, err := store.Load(ctx, pair)
	if err != nil || !found || stored != revoked {
		t.Fatalf("stored: %+v, found=%v, err=%v", stored, found, err)
	}
	// Новый лайк на заблокированной паре по-прежнему отклоняется.
	if _, err := react.React(ctx, 1, 2); !errors.Is(err, ErrPairBlocked) {
		t.Fatalf("like after block: %v", err)
	}
}

func TestUnlikeValidation(t *testing.T) {
	_, unlikes, _, _ := unlikeFixture(t)
	ctx := context.Background()

	if _, err := unlikes.Unlike(ctx, 1, 1); !errors.Is(err, interaction.ErrSameUser) {
		t.Fatalf("self: %v", err)
	}
	if _, err := unlikes.Unlike(ctx, 0, 2); !errors.Is(err, ErrInvalidUnlikeID) {
		t.Fatalf("zero actor: %v", err)
	}
	if _, err := unlikes.Unlike(ctx, 1, -2); !errors.Is(err, ErrInvalidUnlikeID) {
		t.Fatalf("negative target: %v", err)
	}
	if _, err := unlikes.Unlike(ctx, 1, 3); !errors.Is(err, memory.ErrUserNotFound) {
		t.Fatalf("unknown target: %v", err)
	}
	if _, err := unlikes.Unlike(ctx, 3, 1); !errors.Is(err, memory.ErrUserNotFound) {
		t.Fatalf("unknown actor: %v", err)
	}
}
