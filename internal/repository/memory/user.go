package memory

import (
	"context"
	"errors"

	"github.com/lasofiko/LinkUp/internal/domain"
)

var (
	ErrUserNotFound      = domain.ErrUserNotFound
	ErrUserAlreadyExists = errors.New("user already exists")
)

type UserRepository struct {
	users map[int]domain.User
}

func NewUserRepository() *UserRepository {
	return &UserRepository{
		users: make(map[int]domain.User),
	}
}

func (r *UserRepository) Create(user domain.User) error {
	if _, exists := r.users[user.ID]; exists {
		return ErrUserAlreadyExists
	}

	r.users[user.ID] = user

	return nil
}

func (r *UserRepository) GetByID(_ context.Context, id int) (domain.User, error) {
	user, exists := r.users[id]

	if !exists {
		return domain.User{}, ErrUserNotFound
	}

	return user, nil
}
