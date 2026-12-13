package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// execInTx runs each statement with the same args in one transaction. Used by
// hard deletes that must clear configuration_patches references first, since
// the patch FKs no longer cascade or null on delete.
func execInTx(ctx context.Context, db *pgxpool.Pool, args []any, stmts ...string) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	for _, stmt := range stmts {
		if _, err := tx.Exec(ctx, stmt, args...); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
