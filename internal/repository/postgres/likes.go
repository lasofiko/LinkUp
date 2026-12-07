package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
)

var ErrPairBlocked = errors.New("pair is blocked")

type FaultHook func(stage string) error

type PairState struct {
	TargetID int
	Liked    bool
	LikedBy  bool
	Mutual   bool
	Blocked  bool
	IsActive bool
}

type InteractionRepo struct {
	db        *sql.DB
	faultHook FaultHook
}

func NewInteractionRepo(db *sql.DB, faultHook FaultHook) *InteractionRepo {
	return &InteractionRepo{db: db, faultHook: faultHook}
}

func canonicalUsers(a, b int) (int, int) {
	if a < b {
		return a, b
	}
	return b, a
}

func (r *InteractionRepo) Like(ctx context.Context, actorID, targetID int) (PairState, error) {
	var out PairState

	if actorID <= 0 || targetID <= 0 {
		return out, fmt.Errorf("invalid user ids: actor=%d target=%d", actorID, targetID)
	}
	if actorID == targetID {
		return out, interaction.ErrSameUser
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return out, fmt.Errorf("begin like tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	firstID, secondID := canonicalUsers(actorID, targetID)

	rows, err := tx.QueryContext(ctx, `
		SELECT id
		FROM users
		WHERE id IN ($1, $2)
		ORDER BY id
		FOR UPDATE
	`, firstID, secondID)
	if err != nil {
		return out, fmt.Errorf("lock pair users: %w", err)
	}
	var foundUsers int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("scan locked user: %w", err)
		}
		foundUsers++
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return out, fmt.Errorf("iterate locked users: %w", err)
	}
	_ = rows.Close()

	if foundUsers < 2 {
		return out, domain.ErrUserNotFound
	}

	var blocked bool
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM pair_blocks
			WHERE first_user_id = $1 AND second_user_id = $2
		)
	`, firstID, secondID).Scan(&blocked)
	if err != nil {
		return out, fmt.Errorf("check pair_blocks: %w", err)
	}
	if blocked {
		return out, ErrPairBlocked
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO likes (from_user_id, to_user_id)
		VALUES ($1, $2)
		ON CONFLICT (from_user_id, to_user_id) DO NOTHING
	`, actorID, targetID)
	if err != nil {
		return out, fmt.Errorf("insert like: %w", err)
	}

	if r.faultHook != nil {
		if err := r.faultHook("after_like_before_match"); err != nil {
			return out, err
		}
	}

	var hasReverse bool
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM likes
			WHERE from_user_id = $1 AND to_user_id = $2
		)
	`, targetID, actorID).Scan(&hasReverse)
	if err != nil {
		return out, fmt.Errorf("check reverse like: %w", err)
	}

	var isActive bool
	if hasReverse {
		err = tx.QueryRowContext(ctx, `
			INSERT INTO matches (first_user_id, second_user_id, is_active)
			VALUES ($1, $2, TRUE)
			ON CONFLICT (first_user_id, second_user_id)
			DO UPDATE SET is_active = TRUE, updated_at = now()
			RETURNING is_active
		`, firstID, secondID).Scan(&isActive)
		if err != nil {
			return out, fmt.Errorf("upsert match: %w", err)
		}
	} else {
		err = tx.QueryRowContext(ctx, `
			SELECT is_active
			FROM matches
			WHERE first_user_id = $1 AND second_user_id = $2
		`, firstID, secondID).Scan(&isActive)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, fmt.Errorf("read match: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return out, fmt.Errorf("commit like tx: %w", err)
	}

	return PairState{
		TargetID: targetID,
		Liked:    true,
		LikedBy:  hasReverse,
		Mutual:   hasReverse && isActive,
		Blocked:  false,
		IsActive: isActive,
	}, nil
}

func (r *InteractionRepo) GetPair(ctx context.Context, actorID, targetID int) (PairState, error) {
	var out PairState
	if actorID == targetID {
		return out, interaction.ErrSameUser
	}

	firstID, secondID := canonicalUsers(actorID, targetID)

	var foundUsers int
	if err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM users WHERE id IN ($1, $2)
	`, firstID, secondID).Scan(&foundUsers); err != nil {
		return out, fmt.Errorf("check users: %w", err)
	}
	if foundUsers < 2 {
		return out, domain.ErrUserNotFound
	}

	err := r.db.QueryRowContext(ctx, `
		SELECT
			EXISTS (SELECT 1 FROM likes WHERE from_user_id = $1 AND to_user_id = $2) AS liked,
			EXISTS (SELECT 1 FROM likes WHERE from_user_id = $2 AND to_user_id = $1) AS liked_by,
			EXISTS (SELECT 1 FROM pair_blocks WHERE first_user_id = $3 AND second_user_id = $4) AS blocked,
			COALESCE((SELECT is_active FROM matches WHERE first_user_id = $3 AND second_user_id = $4), FALSE) AS is_active
	`, actorID, targetID, firstID, secondID).Scan(
		&out.Liked,
		&out.LikedBy,
		&out.Blocked,
		&out.IsActive,
	)
	if err != nil {
		return out, fmt.Errorf("query pair state: %w", err)
	}

	out.TargetID = targetID
	out.Mutual = out.Liked && out.LikedBy && out.IsActive
	return out, nil
}
