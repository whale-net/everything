//go:build integration

package main

import (
	"context"
	"database/sql"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

// Same TimescaleDB image as the dev stack; migration 001 needs the extension.
const leaflabTimescaleImage = "timescale/timescaledb:latest-pg16"

func newLeafLabTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: leaflabTimescaleImage})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	if err != nil {
		t.Fatalf("open sql handle: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir).Up(); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return db.Pool
}
