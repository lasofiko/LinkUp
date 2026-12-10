package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/repository/memory"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

// TestUpgradeFromSprint4Schema воспроизводит обновление существующей БД:
// таблицы sprint-4 (matches без id, likes, pair_blocks) с сохранёнными
// данными и учёт применённых миграций main. После Migrate обязаны появиться
// matches.id, interaction_pairs и reactions, данные перенесены (лайк,
// блокировка, связь match с парой), старые таблицы удалены, а команды
// протокола работают поверх мигрированного состояния.
func TestUpgradeFromSprint4Schema(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	drop := []string{
		"DROP TABLE IF EXISTS reactions CASCADE",
		"DROP TABLE IF EXISTS interaction_pairs CASCADE",
		"DROP TABLE IF EXISTS profile_interests CASCADE",
		"DROP TABLE IF EXISTS profiles CASCADE",
		"DROP TABLE IF EXISTS matches CASCADE",
		"DROP TABLE IF EXISTS likes CASCADE",
		"DROP TABLE IF EXISTS pair_blocks CASCADE",
		"DELETE FROM schema_migrations",
	}
	for _, stmt := range drop {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("setup %q: %v", stmt, err)
		}
	}

	oldSchema := []string{
		`CREATE TABLE matches (
			first_user_id  BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
			second_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
			is_active      BOOLEAN     NOT NULL,
			created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT matches_pkey PRIMARY KEY (first_user_id, second_user_id),
			CONSTRAINT matches_ordered_pair CHECK (first_user_id < second_user_id)
		)`,
		`CREATE TABLE likes (
			from_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
			to_user_id   BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
			created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT likes_pkey PRIMARY KEY (from_user_id, to_user_id),
			CONSTRAINT likes_no_self CHECK (from_user_id <> to_user_id)
		)`,
		`CREATE TABLE pair_blocks (
			first_user_id  BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
			second_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
			created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT pair_blocks_pkey PRIMARY KEY (first_user_id, second_user_id),
			CONSTRAINT pair_blocks_ordered_pair CHECK (first_user_id < second_user_id)
		)`,
		`INSERT INTO schema_migrations (filename) VALUES
			('001_create_users.sql'),
			('004_create_matches.sql'),
			('006_create_pair_state.sql')`,
	}
	for _, stmt := range oldSchema {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("old schema %q: %v", stmt, err)
		}
	}

	createUser(t, db, 1, "a")
	createUser(t, db, 2, "b")
	createUser(t, db, 3, "c")
	fixtures := []string{
		// лайк 1 -> 2: переносится в reactions
		"INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 2)",
		// блокировка пары 1-3: переносится в interaction_pairs.blocked
		"INSERT INTO pair_blocks (first_user_id, second_user_id) VALUES (1, 3)",
		// активный match пары 2-3: пара должна получить match_id
		"INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (2, 3, TRUE)",
	}
	for _, stmt := range fixtures {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}

	if err := Migrate(ctx, db, "../../../migrations"); err != nil {
		t.Fatalf("upgrade migrate: %v", err)
	}

	// Таблицы sprint-4 удалены после переноса данных.
	for _, table := range []string{"likes", "pair_blocks"} {
		var count int
		if err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1",
			table).Scan(&count); err != nil {
			t.Fatalf("check table %s dropped: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("table %s must be dropped after migration", table)
		}
	}

	store := NewPairStore(db)

	pair12, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	state, found, err := store.Load(ctx, pair12)
	if err != nil || !found {
		t.Fatalf("like 1->2 must survive upgrade: found=%v err=%v", found, err)
	}
	if !state.HasLike(1, 2) || state.HasLike(2, 1) || state.Blocked {
		t.Fatalf("migrated like lost or twisted: %+v", state)
	}

	pair13, err := interaction.NewPair(1, 3)
	if err != nil {
		t.Fatal(err)
	}
	state, found, err = store.Load(ctx, pair13)
	if err != nil || !found || !state.Blocked {
		t.Fatalf("block 1-3 must survive upgrade: found=%v state=%+v err=%v", found, state, err)
	}

	pair23, err := interaction.NewPair(2, 3)
	if err != nil {
		t.Fatal(err)
	}
	state, found, err = store.Load(ctx, pair23)
	if err != nil || !found || !state.MatchActive || state.MatchID == 0 {
		t.Fatalf("match 2-3 must stay linked to the pair: found=%v state=%+v err=%v", found, state, err)
	}
	if active, ok, err := store.MatchStatus(ctx, pair23); err != nil || !ok || !active {
		t.Fatalf("match status: active=%v found=%v err=%v", active, ok, err)
	}

	// Команды протокола работают поверх мигрированного состояния:
	// встречный лайк 2 -> 1 создаёт match для пары 1-2.
	users := memory.NewUserRepository()
	for _, user := range []domain.User{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}, {ID: 3, Name: "c"}} {
		if err := users.Create(user); err != nil {
			t.Fatal(err)
		}
	}
	profiles := memory.NewProfiles([]domain.Profile{
		{UserID: 1, Available: true},
		{UserID: 2, Available: true},
	})
	react := usecase.NewReactService(users, profiles, store)
	mutual, err := react.React(ctx, 2, 1)
	if err != nil {
		t.Fatalf("react on migrated state: %v", err)
	}
	if !mutual.IsMutual() || !mutual.MatchActive || mutual.MatchID == 0 {
		t.Fatalf("react must create a match on migrated state: %+v", mutual)
	}

	// Заблокированная пара остаётся заблокированной для команд.
	if _, err := react.React(ctx, 1, 3); !errors.Is(err, usecase.ErrPairBlocked) {
		t.Fatalf("expected ErrPairBlocked on migrated block, got %v", err)
	}
}
