package repository

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lasofiko/LinkUp/internal/domain"
)

// Общие ошибки хранилищ. Реализации (postgres, memory) переводят
// технические сбои в эти категории, чтобы вызывающий код мог принять
// решение о повторе, не зная деталей драйвера.
//
// Категории совпадают с доменными ошибками backend (domain.ErrTransactionRetryable
// и domain.ErrCommitUnconfirmed): это одни и те же сентинели, поэтому
// errors.Is работает в обе стороны, а HTTP-слой маппит их в коды
// transaction_retryable и commit_unconfirmed.
var (
	// ErrTemporary — временный отказ хранилища: конфликт сериализации,
	// дедлок, обрыв соединения до commit, исчерпание пула соединений.
	// Транзакция гарантированно откачена, команду можно повторить.
	ErrTemporary = domain.ErrTransactionRetryable

	// ErrCommitUnknown — commit не подтверждён: соединение оборвалось
	// во время COMMIT, и неизвестно, зафиксирована ли транзакция.
	// Слепой повтор команды недопустим: сначала нужно прочитать
	// актуальное состояние и убедиться, что изменение не применилось.
	ErrCommitUnknown = domain.ErrCommitUnconfirmed

	// ErrTransactionAborted — подтверждённый откат транзакции: отмена
	// контекста до COMMIT или уже завершённая транзакция (sql.ErrTxDone).
	// Изменения точно не зафиксированы, поэтому это не ErrCommitUnknown.
	ErrTransactionAborted = errors.New("transaction rolled back")
)

// IsTemporary reports whether err is a temporary storage failure.
func IsTemporary(err error) bool {
	return errors.Is(err, ErrTemporary)
}

// IsCommitUnknown reports whether err means the commit outcome is unknown.
func IsCommitUnknown(err error) bool {
	return errors.Is(err, ErrCommitUnknown)
}

// IsAborted reports whether the transaction was confirmed rolled back.
func IsAborted(err error) bool {
	return errors.Is(err, ErrTransactionAborted)
}

// SQLState returns the PostgreSQL SQLSTATE code if err wraps a pgconn.PgError.
func SQLState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// Constraint returns the violated PostgreSQL constraint name if present.
func Constraint(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}
