package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrSchemaMissing — PostgreSQL доступен (Ping успешен), но схема ещё
// не применена: таблиц миграций и ядра пар нет в текущей search_path.
var ErrSchemaMissing = errors.New("database schema is not migrated")

var coreTables = []string{
	"schema_migrations",
	"users",
	"profiles",
	"profile_interests",
	"interaction_pairs",
	"reactions",
	"matches",
}

// CheckSchema проверяет наличие схемы в текущей схеме подключения
// (учитывает search_path, поэтому работает и для изолированных
// acceptance-схем). Пустая БД после Ping — ErrSchemaMissing.
func CheckSchema(ctx context.Context, db *sql.DB) error {
	query := `
		SELECT table_name
		FROM information_schema.tables
		WHERE table_schema = current_schema()
		  AND table_name = ANY($1::text[])`
	rows, err := db.QueryContext(ctx, query, "{"+joinCSV(coreTables)+"}")
	if err != nil {
		return mapError(fmt.Errorf("check schema tables: %w", err))
	}
	defer func() { _ = rows.Close() }()

	found := make(map[string]bool, len(coreTables))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return fmt.Errorf("scan schema table: %w", err)
		}
		found[name] = true
	}
	if err := rows.Err(); err != nil {
		return mapError(fmt.Errorf("read schema tables: %w", err))
	}
	for _, name := range coreTables {
		if !found[name] {
			return fmt.Errorf("%w: missing table %s", ErrSchemaMissing, name)
		}
	}
	return nil
}

func joinCSV(names []string) string {
	out := make([]byte, 0, len(names)*20)
	for i, name := range names {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, name...)
	}
	return string(out)
}
