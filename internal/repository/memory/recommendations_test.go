package memory

import (
	"context"
	"reflect"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
)

func TestProfilesRecommendationWindow(t *testing.T) {
	ctx := context.Background()
	profiles := NewProfiles([]domain.Profile{
		{UserID: 13, City: "Moscow", Interests: []domain.Interest{"Go", "Music"}},
		{UserID: 11, City: "Moscow", Interests: []domain.Interest{"Go"}},
		{UserID: 12, City: "Moscow", Interests: []domain.Interest{"Go"}},
	})

	ids, err := profiles.ListProfileIDs(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{11, 12}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	if _, err := profiles.ListProfileIDs(ctx, 0); err == nil {
		t.Fatal("expected error for non-positive limit")
	}

	batch, err := profiles.ListProfilesByIDs(ctx, []int{13, 11, 999})
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{11, 13}; !reflect.DeepEqual([]int{batch[0].UserID, batch[1].UserID}, want) {
		t.Fatalf("batch ids = %+v, want %v", batch, want)
	}
	if want := []domain.Interest{"Go", "Music"}; !reflect.DeepEqual(batch[1].Interests, want) {
		t.Fatalf("interests = %v, want %v", batch[1].Interests, want)
	}
	empty, err := profiles.ListProfilesByIDs(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty batch = %v, err=%v", empty, err)
	}
}

func TestPairStoreDiscoveryExclusions(t *testing.T) {
	ctx := context.Background()
	store := NewPairStore()
	pairLiked, _ := interaction.NewPair(1, 2)
	pairBlocked, _ := interaction.NewPair(1, 3)
	pairIncoming, _ := interaction.NewPair(1, 4)

	if err := store.Save(ctx, interaction.State{Pair: pairLiked, FirstLikesSecond: true}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, interaction.State{Pair: pairBlocked, FirstLikesSecond: true, SecondLikesFirst: true, Blocked: true}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, interaction.State{Pair: pairIncoming, SecondLikesFirst: true}); err != nil {
		t.Fatal(err)
	}

	excluded, err := store.DiscoveryExclusions(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]struct{}{2: {}, 3: {}}
	if !reflect.DeepEqual(excluded, want) {
		t.Fatalf("excluded = %v, want %v", excluded, want)
	}
}
