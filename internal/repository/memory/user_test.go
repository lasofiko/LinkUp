package memory

import (
	"context"
	"errors"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func TestUserRepositoryCreate(t *testing.T) {
	repo := NewUserRepository()

	user := domain.User{
		ID:    1,
		Name:  "Sofa",
		Email: "sofa@example.com",
	}

	err := repo.Create(user)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	savedUser, err := repo.GetByID(context.Background(), 1)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if savedUser.ID != user.ID {
		t.Errorf(
			"expected user ID %d, got %d",
			user.ID,
			savedUser.ID,
		)
	}
}
func TestUserRepositoryGetByIDNotFound(t *testing.T) {
	repo := NewUserRepository()

	_, err := repo.GetByID(context.Background(), 999)

	if !errors.Is(err, ErrUserNotFound) {
		t.Errorf(
			"expected ErrUserNotFound, got %v",
			err,
		)
	}
}
func TestUserRepositoryDuplicateUser(t *testing.T) {
	repo := NewUserRepository()

	user := domain.User{
		ID:   1,
		Name: "Sofa",
	}

	err := repo.Create(user)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	err = repo.Create(user)

	if !errors.Is(err, ErrUserAlreadyExists) {
		t.Errorf(
			"expected ErrUserAlreadyExists, got %v",
			err,
		)
	}
}
