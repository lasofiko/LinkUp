package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lasofiko/LinkUp/internal/domain"
)

// SeedUsers вставляет демо-пользователей как фикстуры: строки users нужны
// как якорь внешних ключей для likes/pair_blocks/matches. Существующие
// пользователи пропускаются, поэтому вызов при каждом старте безопасен.
func SeedUsers(ctx context.Context, pool *pgxpool.Pool, users []domain.User) error {
	for _, user := range users {
		if _, err := pool.Exec(ctx, `
			INSERT INTO users (id, name, email)
			VALUES ($1, $2, NULLIF($3, ''))
			ON CONFLICT (id) DO NOTHING`,
			int64(user.ID), user.Name, user.Email); err != nil {
			return fmt.Errorf("seed user %d: %w", user.ID, err)
		}
	}
	return nil
}
