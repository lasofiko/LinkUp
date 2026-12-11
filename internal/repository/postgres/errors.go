package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lasofiko/LinkUp/internal/repository"
)

// Временные SQLSTATE: serialization_failure, deadlock_detected,
// lock_not_available, too_many_connections. Транзакция после них
// гарантированно откачена, команду можно повторить.
var temporaryPGCodes = map[string]bool{
	"40001": true,
	"40P01": true,
	"55P03": true,
	"53300": true,
}

// mapError переводит ошибки выполнения запроса в общие ошибки хранилища.
// Ошибки ограничений целостности (23502/23503/23505/23514 с конкретным
// ConstraintName) и отмена контекста возвращаются без обёртки.
func mapError(err error) error {
	if err == nil {
		return nil
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code := pgErr.Code
		if temporaryPGCodes[code] || strings.HasPrefix(code, "08") ||
			code == "57P01" || code == "57P02" || code == "57P03" {
			return fmt.Errorf("%w: %w", repository.ErrTemporary, err)
		}
		return err
	}

	// Отмена контекста — решение вызывающего, а не сбой хранилища.
	// Проверка до net.Error: context.DeadlineExceeded реализует net.Error.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return fmt.Errorf("%w: %w", repository.ErrTemporary, err)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, sql.ErrConnDone) {
		return fmt.Errorf("%w: %w", repository.ErrTemporary, err)
	}

	return err
}

// mapCommitError отличает подтверждённый откат от неизвестного исхода COMMIT:
//   - sql.ErrTxDone или отменённый контекст — транзакция завершена/откачена,
//     изменения не зафиксированы (repository.ErrTransactionAborted);
//   - прочая ошибка COMMIT (обрыв соединения и т.п.) — COMMIT мог дойти
//     до PostgreSQL, исход неизвестен (repository.ErrCommitUnknown).
func mapCommitError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrTxDone) {
		return fmt.Errorf("%w: %w", repository.ErrTransactionAborted, err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%w: %w", repository.ErrTransactionAborted, errors.Join(ctxErr, err))
	}
	return fmt.Errorf("%w: %w", repository.ErrCommitUnknown, err)
}
