package postgres

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func transactionError(err error, commit bool) error {
	if err == nil || errors.Is(err, domain.ErrCommitUnconfirmed) || errors.Is(err, domain.ErrTransactionRetryable) {
		return err
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if pg.Code == "40001" || pg.Code == "40P01" {
			return fmt.Errorf("%w: %w", domain.ErrTransactionRetryable, err)
		}
		if !commit || (!strings.HasPrefix(pg.Code, "08") && pg.Code != "40003" && !strings.HasPrefix(pg.Code, "57")) {
			return err
		}
	}
	if commit && !errors.Is(err, pgx.ErrTxCommitRollback) {
		return fmt.Errorf("%w: %w", domain.ErrCommitUnconfirmed, err)
	}
	return err
}
