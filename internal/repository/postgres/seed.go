package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
)

// SeedUsers вставляет демо-пользователей как фикстуры: строки users нужны
// как якорь внешних ключей для reactions/interaction_pairs/matches.
// Существующие пользователи пропускаются, поэтому вызов при каждом старте
// безопасен.
func SeedUsers(ctx context.Context, db *sql.DB, users []domain.User) error {
	for _, user := range users {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO users (id, name, email)
			VALUES ($1, $2, NULLIF($3, ''))
			ON CONFLICT (id) DO NOTHING`,
			int64(user.ID), user.Name, user.Email); err != nil {
			return fmt.Errorf("seed user %d: %w", user.ID, err)
		}
	}
	return nil
}

func SeedProfiles(ctx context.Context, db *sql.DB, profiles []domain.Profile) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, p := range profiles {
		tag, err := tx.ExecContext(ctx, "INSERT INTO profiles (user_id, city, available, version) VALUES ($1,$2,$3,$4) ON CONFLICT (user_id) DO NOTHING", p.UserID, p.City, p.Available, p.Version)
		if err != nil {
			return err
		}
		rows, err := tag.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			continue
		}
		for i, interest := range p.Interests {
			if _, err := tx.ExecContext(ctx, "INSERT INTO profile_interests (user_id, interest, position) VALUES ($1,$2,$3)", p.UserID, string(interest), i); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
