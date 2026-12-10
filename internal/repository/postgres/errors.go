package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"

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
// Ошибки домена (ограничения целостности и т.п.) и отмена контекста
// возвращаются без обёртки.
func mapError(err error) error {
	if err == nil {
		return nil
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if temporaryPGCodes[pgErr.Code] {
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

// mapCommitError классифицирует ошибку COMMIT: соединение могло оборваться
// после отправки COMMIT, поэтому исход транзакции неизвестен и слепой
// повтор команды недопустим — repository.ErrCommitUnknown.
// sql.ErrTxDone означает, что транзакция уже завершена раньше
// (программная ошибка), и возвращается без обёртки.
func mapCommitError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrTxDone) {
		return err
	}
	return fmt.Errorf("%w: %w", repository.ErrCommitUnknown, err)
}
