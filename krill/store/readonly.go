package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// database is how every store in this package reaches Postgres: a pool, or a
// readOnlyDB over one.
type database interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var (
	_ database = (*pgxpool.Pool)(nil)
	_ database = readOnlyDB{}
)

// ReadOnly returns a Store over the same pool through which Postgres refuses
// every write. onRefused, if not nil, is called for each refused write with
// the context the write was given. A Store that is already read-only is
// returned as it is.
func (s *Store) ReadOnly(onRefused func(context.Context, error)) *Store {
	if _, already := s.pool.(readOnlyDB); already {
		return s
	}
	if onRefused == nil {
		onRefused = func(context.Context, error) {}
	}
	return &Store{pool: readOnlyDB{pool: s.pool.(*pgxpool.Pool), onRefused: onRefused}}
}

// InReadOnlyTx runs fn with a Store bound to one read-only transaction, so a
// multi-query read takes one pooled connection instead of acquiring one per
// statement. A Store that is already read-only keeps its own enforcement.
func (s *Store) InReadOnlyTx(ctx context.Context, fn func(*Store) error) error {
	var (
		tx  pgx.Tx
		err error
	)
	if pool, ok := s.pool.(*pgxpool.Pool); ok {
		tx, err = pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	} else {
		tx, err = s.pool.Begin(ctx)
	}
	if err != nil {
		return fmt.Errorf("begin read-only tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a failed rollback discards the connection
	if err := fn(&Store{pool: tx}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit read-only tx: %w", err)
	}
	return nil
}

// readOnlyDB runs every statement in a READ ONLY transaction: one of its own,
// or the caller's. It relies on no connection or session setting, so it holds
// on a reused or new connection and behind a connection pooler, and leaves
// nothing behind for the connection's next user.
type readOnlyDB struct {
	pool      *pgxpool.Pool
	onRefused func(context.Context, error)
}

// beginReadOnly fails, by dividing by zero, unless the server reports the
// transaction as read-only. Its SELECT also takes the first snapshot, after
// which Postgres refuses to make the transaction writable.
const beginReadOnly = `BEGIN READ ONLY; SELECT 1 / (current_setting('transaction_read_only') = 'on')::int`

// Begin implements database. Every other method goes through it.
func (d readOnlyDB) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := d.pool.BeginTx(ctx, pgx.TxOptions{BeginQuery: beginReadOnly})
	if err != nil {
		return nil, fmt.Errorf("begin confirmed read-only transaction: %w", err)
	}
	return readOnlyTx{Tx: tx, onRefused: d.onRefused}, nil
}

// Exec implements database.
func (d readOnlyDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tx, err := d.Begin(ctx)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a failed rollback discards the connection
	return tx.Exec(ctx, sql, args...)
}

// Query implements database. The transaction ends when the rows are closed.
func (d readOnlyDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	tx, err := d.Begin(ctx)
	if err != nil {
		return nil, err
	}
	end := func() { _ = tx.Rollback(ctx) }
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		end()
		return nil, err
	}
	return &closingRows{Rows: rows, onClose: end}, nil
}

// QueryRow implements database. The query runs when the row is scanned.
func (d readOnlyDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return rowFunc(func(dest ...any) error {
		tx, err := d.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx) //nolint:errcheck // a failed rollback discards the connection
		return tx.QueryRow(ctx, sql, args...).Scan(dest...)
	})
}

// readOnlyTx is a READ ONLY transaction that reports each write refused.
type readOnlyTx struct {
	pgx.Tx
	onRefused func(context.Context, error)
}

// note reports err if it is Postgres refusing a write, and returns it.
func (t readOnlyTx) note(ctx context.Context, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "25006" { // read_only_sql_transaction
		t.onRefused(ctx, err)
	}
	return err
}

func (t readOnlyTx) Begin(ctx context.Context) (pgx.Tx, error) {
	nested, err := t.Tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return readOnlyTx{Tx: nested, onRefused: t.onRefused}, nil
}

func (t readOnlyTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := t.Tx.Exec(ctx, sql, args...)
	return tag, t.note(ctx, err)
}

func (t readOnlyTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := t.Tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, t.note(ctx, err)
	}
	return &closingRows{Rows: rows, onClose: func() { _ = t.note(ctx, rows.Err()) }}, nil
}

func (t readOnlyTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := t.Tx.QueryRow(ctx, sql, args...)
	return rowFunc(func(dest ...any) error { return t.note(ctx, row.Scan(dest...)) })
}

func (t readOnlyTx) CopyFrom(ctx context.Context, table pgx.Identifier, columns []string, src pgx.CopyFromSource) (int64, error) {
	n, err := t.Tx.CopyFrom(ctx, table, columns, src)
	return n, t.note(ctx, err)
}

func (t readOnlyTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	return closingBatch{BatchResults: t.Tx.SendBatch(ctx, b), note: func(err error) error { return t.note(ctx, err) }}
}

// rowFunc is a pgx.Row made from its Scan.
type rowFunc func(dest ...any) error

func (f rowFunc) Scan(dest ...any) error { return f(dest...) }

// closingBatch passes the error a batch closes with, which is its first, to
// note.
type closingBatch struct {
	pgx.BatchResults
	note func(error) error
}

func (b closingBatch) Close() error { return b.note(b.BatchResults.Close()) }

// closingRows calls onClose once, when the rows are closed. Like pgx's own
// rows, they close at the end or on an error, not only on Close.
type closingRows struct {
	pgx.Rows
	onClose func()
	closed  bool
}

func (r *closingRows) Close() {
	r.Rows.Close()
	if !r.closed {
		r.closed = true
		r.onClose()
	}
}

func (r *closingRows) Next() bool {
	more := r.Rows.Next()
	if !more {
		r.Close()
	}
	return more
}

func (r *closingRows) Scan(dest ...any) error {
	err := r.Rows.Scan(dest...)
	if err != nil {
		r.Close()
	}
	return err
}

func (r *closingRows) Values() ([]any, error) {
	values, err := r.Rows.Values()
	if err != nil {
		r.Close()
	}
	return values, err
}
