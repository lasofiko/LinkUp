package postgres

import (
	"context"
	"reflect"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func seedWindowProfiles(t *testing.T) *ProfileRepository {
	t.Helper()
	db := testDB(t)
	ctx := context.Background()
	for _, id := range []int{11, 12, 13} {
		createUser(t, db, id, "user")
		createProfile(t, db, id)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO profile_interests (user_id, interest, position)
		VALUES (11, 'Go', 0), (11, 'Music', 1), (13, 'Go', 0), (13, 'Chess', 1), (12, 'Go', 0)`); err != nil {
		t.Fatalf("seed interests: %v", err)
	}
	return NewProfileRepository(db)
}

func TestPGProfileIDsWindow(t *testing.T) {
	repo := seedWindowProfiles(t)
	ctx := context.Background()

	ids, err := repo.ListProfileIDs(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{11, 12}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	ids, err = repo.ListProfileIDs(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{11, 12, 13}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	if _, err := repo.ListProfileIDs(ctx, 0); err == nil {
		t.Fatal("expected error for non-positive limit")
	}
}

func TestPGListProfilesByIDsBatch(t *testing.T) {
	repo := seedWindowProfiles(t)
	ctx := context.Background()

	profiles, err := repo.ListProfilesByIDs(ctx, []int{13, 11, 999})
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 2 || profiles[0].UserID != 11 || profiles[1].UserID != 13 {
		t.Fatalf("profiles = %+v, want ordered 11,13", profiles)
	}
	if want := []domain.Interest{"Go", "Music"}; !reflect.DeepEqual(profiles[0].Interests, want) {
		t.Fatalf("profile 11 interests = %v, want %v", profiles[0].Interests, want)
	}
	if want := []domain.Interest{"Go", "Chess"}; !reflect.DeepEqual(profiles[1].Interests, want) {
		t.Fatalf("profile 13 interests = %v, want %v", profiles[1].Interests, want)
	}

	empty, err := repo.ListProfilesByIDs(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty batch = %v, err=%v", empty, err)
	}
	tooMany := make([]int, 101)
	if _, err := repo.ListProfilesByIDs(ctx, tooMany); err == nil {
		t.Fatal("expected error for batch larger than 100")
	}
}
