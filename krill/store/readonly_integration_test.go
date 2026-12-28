//go:build integration

package store

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
)

// newReadOnlyProbe returns a read-only Store over a pool of one connection, so
// that every statement reuses it and one left open would hang the test. The
// refusals counter counts calls to onRefused.
func newReadOnlyProbe(t *testing.T) (ro *Store, pool *pgxpool.Pool, refusals *int) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dbtest.NewPostgres(t.Context(), t, dbtest.Options{}).ConnString)
	require.NoError(t, err)
	cfg.MaxConns = 1
	pool, err = pgxpool.NewWithConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(t.Context(), `CREATE TABLE probe (n INT)`)
	require.NoError(t, err)
	refusals = new(int)
	return New(pool).ReadOnly(func(context.Context, error) { *refusals++ }), pool, refusals
}

func TestReadOnly_RefusesEveryKindOfWrite(t *testing.T) {
	ro, pool, refusals := newReadOnlyProbe(t)
	const insert = `INSERT INTO probe VALUES ($1) RETURNING n`
	inTx := func(ctx context.Context, f func(pgx.Tx) error) error {
		tx, err := ro.pool.Begin(ctx)
		require.NoError(t, err)
		defer tx.Rollback(ctx) //nolint:errcheck
		return f(tx)
	}

	for name, write := range map[string]func(context.Context) error{
		"exec": func(ctx context.Context) error {
			_, err := ro.pool.Exec(ctx, insert, 1)
			return err
		},
		"exec without arguments": func(ctx context.Context) error {
			_, err := ro.pool.Exec(ctx, `DROP TABLE probe`)
			return err
		},
		"query": func(ctx context.Context) error {
			rows, err := ro.pool.Query(ctx, insert, 1)
			require.NoError(t, err)
			_, err = pgx.CollectRows(rows, pgx.RowTo[int])
			return err
		},
		"query row": func(ctx context.Context) error {
			var n int
			return ro.pool.QueryRow(ctx, insert, 1).Scan(&n)
		},
		"transaction": func(ctx context.Context) error {
			return inTx(ctx, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, insert, 1)
				return err
			})
		},
		"savepoint": func(ctx context.Context) error {
			return inTx(ctx, func(tx pgx.Tx) error {
				nested, err := tx.Begin(ctx)
				require.NoError(t, err)
				var n int
				return nested.QueryRow(ctx, insert, 1).Scan(&n)
			})
		},
		"batch": func(ctx context.Context) error {
			return inTx(ctx, func(tx pgx.Tx) error {
				b := &pgx.Batch{}
				b.Queue(insert, 1)
				return tx.SendBatch(ctx, b).Close()
			})
		},
		"copy": func(ctx context.Context) error {
			return inTx(ctx, func(tx pgx.Tx) error {
				_, err := tx.CopyFrom(ctx, pgx.Identifier{"probe"}, []string{"n"}, pgx.CopyFromRows([][]any{{1}}))
				return err
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			*refusals = 0
			var pgErr *pgconn.PgError
			require.ErrorAs(t, write(t.Context()), &pgErr)
			assert.Equal(t, "25006", pgErr.Code)
			assert.Equal(t, 1, *refusals)
			var n int
			require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM probe`).Scan(&n))
			assert.Zero(t, n)
		})
	}
}

func TestReadOnly_CannotBeMadeWritableAndLeavesThePoolWritable(t *testing.T) {
	ro, pool, _ := newReadOnlyProbe(t)
	ctx := t.Context()
	tx, err := ro.pool.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SET TRANSACTION READ WRITE`)
	assert.ErrorContains(t, err, "must be set before any query")
	require.NoError(t, tx.Rollback(ctx))

	// A session setting made through the guard does not outlive its statement.
	_, err = ro.pool.Exec(ctx, `SET default_transaction_read_only = off`)
	require.NoError(t, err)
	_, err = ro.pool.Exec(ctx, `INSERT INTO probe VALUES (1)`)
	assert.Error(t, err)

	// The normal store shares the connection and still writes.
	_, err = pool.Exec(ctx, `INSERT INTO probe VALUES (1)`)
	require.NoError(t, err)
	rows, err := ro.pool.Query(ctx, `SELECT n FROM probe`)
	require.NoError(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowTo[int])
	require.NoError(t, err)
	assert.Equal(t, []int{1}, got)
	assert.Zero(t, pool.Stat().AcquiredConns())
	assert.Same(t, ro, ro.ReadOnly(nil))
}

func TestReadOnly_ConfirmationFailsOnAWritableTransaction(t *testing.T) {
	_, pool, _ := newReadOnlyProbe(t)
	_, err := pool.BeginTx(t.Context(), pgx.TxOptions{BeginQuery: "BEGIN READ WRITE" + beginReadOnly[len("BEGIN READ ONLY"):]})
	assert.ErrorContains(t, err, "division by zero")
}
