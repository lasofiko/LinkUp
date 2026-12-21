package usecase

import (
	"context"

	"github.com/lasofiko/LinkUp/internal/domain"
)

type UserRepository interface {
	Create(user domain.User) error
	GetByID(ctx context.Context, id int) (domain.User, error)
	GetAll() ([]domain.User, error)
}

type UserUseCase struct {
	repository UserRepository
}

func NewUserUseCase(repository UserRepository) *UserUseCase {
	return &UserUseCase{
		repository: repository,
	}
}

func (u *UserUseCase) CreateUser(user domain.User) error {
	return u.repository.Create(user)
}

func (u *UserUseCase) GetUser(ctx context.Context, id int) (domain.User, error) {
	return u.repository.GetByID(ctx, id)
}

func (u *UserUseCase) GetUsers() ([]domain.User, error) {
	return u.repository.GetAll()
}
