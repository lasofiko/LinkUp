package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
)

// Фикстурные ID: подходящий профиль, исключаемые профили, отсутствие
// реакций, одиночный лайк, активный match и блокировка.
const (
	FixtureSuitableID    = 101
	FixtureUnavailableID = 102
	FixtureEmptyPairID   = 103
	FixtureSingleLikeID  = 104
	FixtureMatchedID     = 105
	FixtureBlockedID     = 106
)

func FixtureUsers() []domain.User {
	return []domain.User{
		{ID: FixtureSuitableID, Name: "Fixture Suitable"},
		{ID: FixtureUnavailableID, Name: "Fixture Unavailable"},
		{ID: FixtureEmptyPairID, Name: "Fixture Empty Pair"},
		{ID: FixtureSingleLikeID, Name: "Fixture Single Like"},
		{ID: FixtureMatchedID, Name: "Fixture Matched"},
		{ID: FixtureBlockedID, Name: "Fixture Blocked"},
	}
}

func FixtureProfiles() []domain.Profile {
	return []domain.Profile{
		{UserID: FixtureSuitableID, City: "Moscow", Interests: []domain.Interest{"Go", "Music"}, Available: true, Version: 1},
		{UserID: FixtureUnavailableID, City: "Moscow", Interests: []domain.Interest{"Go"}, Available: false, Version: 1},
		{UserID: FixtureEmptyPairID, City: "Moscow", Interests: []domain.Interest{"Go"}, Available: true, Version: 1},
		{UserID: FixtureSingleLikeID, City: "Moscow", Interests: []domain.Interest{"Music"}, Available: true, Version: 1},
		{UserID: FixtureMatchedID, City: "Moscow", Interests: []domain.Interest{"Go"}, Available: true, Version: 1},
		{UserID: FixtureBlockedID, City: "Moscow", Interests: []domain.Interest{"Chess"}, Available: true, Version: 1},
	}
}

// SeedFixtures создаёт проверяемый набор состояний пар для сценария
// приёмки. Повторный запуск идемпотентен: существующие фикстурные записи
// приводятся к ожидаемому состоянию. Пользовательские (не фикстурные)
// данные не затрагиваются.
func SeedFixtures(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin fixtures: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := seedUsers(ctx, tx, FixtureUsers()); err != nil {
		return err
	}
	if err := seedProfiles(ctx, tx, FixtureProfiles()); err != nil {
		return err
	}

	anchor := FixtureSuitableID
	for _, id := range []int{FixtureEmptyPairID, FixtureSingleLikeID, FixtureMatchedID, FixtureBlockedID} {
		pair, err := interaction.NewPair(anchor, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO interaction_pairs (first_user_id, second_user_id)
			VALUES ($1, $2)
			ON CONFLICT (first_user_id, second_user_id)
			DO UPDATE SET blocked = FALSE, match_id = NULL, updated_at = now()`,
			pair.FirstUserID, pair.SecondUserID); err != nil {
			return fmt.Errorf("fixture pair %v: %w", pair, err)
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM reactions WHERE first_user_id = $1 AND second_user_id = $2`,
			pair.FirstUserID, pair.SecondUserID); err != nil {
			return fmt.Errorf("reset fixture reactions %v: %w", pair, err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE matches SET is_active = FALSE, updated_at = now()
			WHERE first_user_id = $1 AND second_user_id = $2 AND is_active`,
			pair.FirstUserID, pair.SecondUserID); err != nil {
			return fmt.Errorf("reset fixture match %v: %w", pair, err)
		}
	}

	if err := upsertFixtureReaction(ctx, tx, FixtureSingleLikeID, anchor); err != nil {
		return err
	}
	if err := upsertFixtureReaction(ctx, tx, FixtureMatchedID, anchor); err != nil {
		return err
	}
	if err := upsertFixtureReaction(ctx, tx, anchor, FixtureMatchedID); err != nil {
		return err
	}

	matchPair, _ := interaction.NewPair(anchor, FixtureMatchedID)
	var matchID int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO matches (first_user_id, second_user_id, is_active)
		VALUES ($1, $2, TRUE)
		ON CONFLICT (first_user_id, second_user_id)
		DO UPDATE SET is_active = TRUE, updated_at = now()
		RETURNING id`,
		matchPair.FirstUserID, matchPair.SecondUserID).Scan(&matchID); err != nil {
		return fmt.Errorf("fixture match: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE interaction_pairs SET match_id = $3, updated_at = now()
		WHERE first_user_id = $1 AND second_user_id = $2`,
		matchPair.FirstUserID, matchPair.SecondUserID, matchID); err != nil {
		return fmt.Errorf("fixture match link: %w", err)
	}

	blockedPair, _ := interaction.NewPair(anchor, FixtureBlockedID)
	if _, err := tx.ExecContext(ctx, `
		UPDATE interaction_pairs SET blocked = TRUE, updated_at = now()
		WHERE first_user_id = $1 AND second_user_id = $2`,
		blockedPair.FirstUserID, blockedPair.SecondUserID); err != nil {
		return fmt.Errorf("fixture block: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit fixtures: %w", err)
	}
	return nil
}

func upsertFixtureReaction(ctx context.Context, tx *sql.Tx, from, to int) error {
	first, second := from, to
	if first > second {
		first, second = second, first
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO reactions (from_user_id, to_user_id, first_user_id, second_user_id)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (from_user_id, to_user_id) DO NOTHING`,
		from, to, first, second); err != nil {
		return fmt.Errorf("fixture reaction %d->%d: %w", from, to, err)
	}
	return nil
}
