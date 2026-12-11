package postgres

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

func TestTransactionErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		commit bool
		want   error
	}{
		{&pgconn.PgError{Code: "40001"}, false, domain.ErrTransactionRetryable},
		{&pgconn.PgError{Code: "40P01"}, true, domain.ErrTransactionRetryable},
		{io.EOF, true, domain.ErrCommitUnconfirmed},
		{&pgconn.PgError{Code: "40003"}, true, domain.ErrCommitUnconfirmed},
		{pgx.ErrTxCommitRollback, true, pgx.ErrTxCommitRollback},
		{io.EOF, false, io.EOF},
	} {
		if got := transactionError(tc.err, tc.commit); !errors.Is(got, tc.want) {
			t.Fatalf("transactionError(%v,%v)=%v, want %v", tc.err, tc.commit, got, tc.want)
		}
	}
}

// Real PostgreSQL rejects the SQL statement with a retryable SQLSTATE.
func TestPGTransactionRetryable(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `CREATE FUNCTION fail_retryable_like() RETURNS trigger AS $$
	BEGIN RAISE EXCEPTION 'retry transaction' USING ERRCODE = '40001'; END; $$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := f.pool.Exec(context.Background(), "DROP TRIGGER IF EXISTS fail_retryable_like ON likes"); err != nil {
			t.Error(err)
		}
		if _, err := f.pool.Exec(context.Background(), "DROP FUNCTION IF EXISTS fail_retryable_like()"); err != nil {
			t.Error(err)
		}
	})
	if _, err := f.pool.Exec(ctx, `CREATE TRIGGER fail_retryable_like BEFORE INSERT ON likes
		FOR EACH ROW EXECUTE FUNCTION fail_retryable_like()`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.react.React(ctx, 1, 2); !errors.Is(err, domain.ErrTransactionRetryable) {
		t.Fatalf("expected transaction_retryable: %v", err)
	}
	if f.mustLoad(t) != (interaction.State{}) {
		t.Fatal("failed SQL statement changed the pair")
	}
}

// Commit for real, then simulate a lost acknowledgement at the client boundary.
type unconfirmedDB struct{ pairDB }
type unconfirmedTx struct{ pgx.Tx }

func (d unconfirmedDB) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := d.pairDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return unconfirmedTx{tx}, nil
}

func (t unconfirmedTx) Commit(ctx context.Context) error {
	if err := t.Tx.Commit(ctx); err != nil {
		return err
	}
	return io.EOF
}

func TestPGCommitUnconfirmed(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	store := &PairStore{db: unconfirmedDB{f.pool}}
	service := usecase.NewReactService(f.users, f.profiles, store)
	if _, err := service.React(context.Background(), 1, 2); !errors.Is(err, domain.ErrCommitUnconfirmed) {
		t.Fatalf("expected commit_unconfirmed: %v", err)
	}
	if got := f.mustLoad(t); !got.HasLike(1, 2) {
		t.Fatalf("committed state must be read, not assumed rolled back: %+v", got)
	}
}
