package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func TestUserRepositoryGetByID(t *testing.T) {
	db := testDB(t)
	createUser(t, db, 101, "Fixture Suitable")

	repo := NewUserRepository(db)
	user, err := repo.GetByID(context.Background(), 101)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if user.ID != 101 || user.Name != "Fixture Suitable" {
		t.Fatalf("unexpected user: %+v", user)
	}
}

func TestUserRepositoryGetByIDNotFound(t *testing.T) {
	db := testDB(t)

	repo := NewUserRepository(db)
	_, err := repo.GetByID(context.Background(), 999)
	if !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound, got %v", err)
	}
}
