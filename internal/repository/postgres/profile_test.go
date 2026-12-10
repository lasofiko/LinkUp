package postgres

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

func setupPGEditableProfile(t *testing.T) (*ProfileRepository, *sql.DB) {
	t.Helper()
	db := testDB(t)
	createUser(t, db, 1, "owner")
	createUser(t, db, 2, "other")
	createProfile(t, db, 1)

	ctx := context.Background()
	if _, err := db.ExecContext(ctx,
		"UPDATE profiles SET city = $1 WHERE user_id = $2", "Moscow", 1); err != nil {
		t.Fatalf("set initial city: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		"INSERT INTO profile_interests (user_id, interest, position) VALUES ($1, $2, $3)",
		1, "Go", 0); err != nil {
		t.Fatalf("set initial interest: %v", err)
	}
	return NewProfileRepository(db), db
}

func TestPGProfileEditRoundTrip(t *testing.T) {
	repo, db := setupPGEditableProfile(t)
	ctx := context.Background()

	before, err := repo.GetProfile(ctx, 1)
	if err != nil {
		t.Fatalf("read initial profile: %v", err)
	}
	if before.City != "Moscow" || before.Version != 1 ||
		!before.Available || !reflect.DeepEqual(before.Interests, []domain.Interest{"Go"}) {
		t.Fatalf("unexpected initial profile: %+v", before)
	}

	interests := []domain.Interest{"Music", "Chess"}
	updated, err := repo.UpdateProfile(ctx, 1, before.Version, "Berlin", interests)
	if err != nil {
		t.Fatalf("update profile: %v", err)
	}
	if updated.City != "Berlin" || updated.Version != 2 || !updated.Available ||
		!reflect.DeepEqual(updated.Interests, interests) {
		t.Fatalf("unexpected updated profile: %+v", updated)
	}

	stored, err := NewProfileRepository(db).GetProfile(ctx, 1)
	if err != nil {
		t.Fatalf("read persisted profile: %v", err)
	}
	if !reflect.DeepEqual(stored, updated) {
		t.Fatalf("persisted profile differs: got %+v, want %+v", stored, updated)
	}
}

func TestPGProfileConcurrentEditsOneConflict(t *testing.T) {
	repo, db := setupPGEditableProfile(t)
	db.SetMaxOpenConns(3)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	type outcome struct {
		profile domain.Profile
		err     error
	}
	results := make(chan outcome, 2)
	start := make(chan struct{})

	for _, city := range []string{"Paris", "Rome"} {
		city := city
		go func() {
			<-start
			p, err := repo.UpdateProfile(ctx, 1, 1, city, []domain.Interest{domain.Interest(city)})
			results <- outcome{profile: p, err: err}
		}()
	}
	close(start)

	var winner domain.Profile
	successes, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		select {
		case result := <-results:
			switch {
			case result.err == nil:
				successes++
				winner = result.profile
			case errors.Is(result.err, domain.ErrVersionConflict):
				conflicts++
			default:
				t.Fatalf("unexpected update error: %v", result.err)
			}
		case <-ctx.Done():
			t.Fatalf("concurrent updates timed out: %v", ctx.Err())
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("got %d successful updates and %d conflicts; want 1 and 1", successes, conflicts)
	}

	stored, err := repo.GetProfile(ctx, 1)
	if err != nil {
		t.Fatalf("read final profile: %v", err)
	}
	if stored.Version != 2 || !reflect.DeepEqual(stored, winner) {
		t.Fatalf("winning edit was lost: stored=%+v winner=%+v", stored, winner)
	}
	if _, err := repo.UpdateProfile(ctx, 1, 1, "stale", []domain.Interest{"stale"}); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("old version must conflict, got %v", err)
	}
	stillStored, err := repo.GetProfile(ctx, 1)
	if err != nil || !reflect.DeepEqual(stillStored, winner) {
		t.Fatalf("stale update changed stored profile: got=%+v err=%v", stillStored, err)
	}
}

func TestPGProfileForbiddenAndNotFound(t *testing.T) {
	repo, _ := setupPGEditableProfile(t)
	service := usecase.NewProfileService(repo)
	ctx := context.Background()
	input := usecase.UpdateProfileInput{
		ExpectedVersion: 1,
		City:            "Berlin",
		Interests:       []string{"Go"},
	}

	if _, err := service.UpdateProfile(ctx, 2, 1, input); !errors.Is(err, domain.ErrProfileForbidden) {
		t.Fatalf("foreign actor must be forbidden, got %v", err)
	}
	if _, err := service.GetProfile(ctx, 99); !errors.Is(err, domain.ErrProfileNotFound) {
		t.Fatalf("missing profile on GET, got %v", err)
	}
	if _, err := service.UpdateProfile(ctx, 99, 99, input); !errors.Is(err, domain.ErrProfileNotFound) {
		t.Fatalf("missing profile on PUT, got %v", err)
	}

	stored, err := repo.GetProfile(ctx, 1)
	if err != nil || stored.Version != 1 || stored.City != "Moscow" {
		t.Fatalf("denied edit modified profile: got=%+v err=%v", stored, err)
	}
}
