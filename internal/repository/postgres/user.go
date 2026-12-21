package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
)

// UserRepository читает пользователей из общей таблицы users, чтобы проверки
// участников команд (Like, Block, Revoke, eligibility) в PostgreSQL-режиме
// видели тех же пользователей, что создают миграции и фикстуры (включая
// фикстурные ID 101–106), а не демо-набор 1–5 из памяти.
type UserRepository struct {
	db *sql.DB
}

func NewUserRepository(db *sql.DB) *UserRepository {
	return &UserRepository{db: db}
}

func (r *UserRepository) GetByID(ctx context.Context, id int) (domain.User, error) {
	var user domain.User
	err := r.db.QueryRowContext(ctx, `
		SELECT id, name, COALESCE(email, '')
		FROM users
		WHERE id = $1`, id).Scan(&user.ID, &user.Name, &user.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.User{}, fmt.Errorf("user %d: %w", id, domain.ErrUserNotFound)
	}
	if err != nil {
		return domain.User{}, mapError(fmt.Errorf("read user %d: %w", id, err))
	}
	return user, nil
}
