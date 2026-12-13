package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
)

// SeedUsers вставляет демо-пользователей как фикстуры: строки users нужны
// как якорь внешних ключей для reactions/interaction_pairs/matches.
// Существующие пользователи пропускаются, поэтому вызов безопасен.
func SeedUsers(ctx context.Context, db *sql.DB, users []domain.User) error {
	return seedUsers(ctx, db, users)
}

func seedUsers(ctx context.Context, q querier, users []domain.User) error {
	for _, user := range users {
		if _, err := q.ExecContext(ctx, `
			INSERT INTO users (id, name, email)
			VALUES ($1, $2, NULLIF($3, ''))
			ON CONFLICT (id) DO NOTHING`,
			int64(user.ID), user.Name, user.Email); err != nil {
			return fmt.Errorf("seed user %d: %w", user.ID, err)
		}
	}
	return nil
}

// SeedProfiles вставляет демо-профили: профиль пропускается, если уже есть,
// интересы заполняются только для новых профилей.
func SeedProfiles(ctx context.Context, db *sql.DB, profiles []domain.Profile) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin seed profiles: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := seedProfiles(ctx, tx, profiles); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit seed profiles: %w", err)
	}
	return nil
}

func seedProfiles(ctx context.Context, q querier, profiles []domain.Profile) error {
	for _, p := range profiles {
		var inserted bool
		err := q.QueryRowContext(ctx, `
			INSERT INTO profiles (user_id, city, available, version)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (user_id) DO NOTHING
			RETURNING true`,
			p.UserID, p.City, p.Available, p.Version).Scan(&inserted)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("seed profile %d: %w", p.UserID, err)
		}
		for i, interest := range p.Interests {
			if _, err := q.ExecContext(ctx, `
				INSERT INTO profile_interests (user_id, interest, position)
				VALUES ($1, $2, $3)`,
				p.UserID, string(interest), i); err != nil {
				return fmt.Errorf("seed interest %d for profile %d: %w", i, p.UserID, err)
			}
		}
	}
	return nil
}
