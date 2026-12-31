//go:build integration

// Shared real-Postgres setup for every *_integration_test.go file in this
// package (both the api_integration_test and history_integration_test
// go_test targets embed this file) -- see repository_integration_test.go's
// doc comment and //libs/go/dbtest's README for how to run them.
package main

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/migrate"
)

// leaflabTimescaleImage is the same TimescaleDB-flavoured image the local
// dev Tiltfile uses. dbtest's default postgres:16-alpine image doesn't ship
// the TimescaleDB extension, and migration 001_initial_schema.up.sql runs
// `CREATE EXTENSION timescaledb` and `create_hypertable(...)`, so every
// leaflab integration test needs this image instead of the default.
const leaflabTimescaleImage = "timescale/timescaledb:latest-pg16"

// newLeafLabTestPool provisions a real, throwaway Postgres (via dbtest) and
// applies every real leaflab migration from leaflab/migrate/schema -- the
// exact same embed.FS //leaflab/migrate applies in production -- so these
// tests exercise the actual schema rather than a hand-maintained copy of it.
func newLeafLabTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()

	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: leaflabTimescaleImage})

	sqlDB, err := sql.Open("pgx", db.ConnString)
	if err != nil {
		t.Fatalf("open database/sql handle for migrations: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	if err := runner.Up(); err != nil {
		t.Fatalf("apply real leaflab migrations: %v", err)
	}

	return db.Pool
}

// ownedFixturesSub is the sign-in that owns every fixture board and region.
const ownedFixturesSub = "integration-fixture-owner"

// ownedFixturesCtx signs in as the fixture owner and makes that owner the
// full-history owner of every board and region that has no owner yet, so reads
// see the fixtures seeded so far. Idempotent; call it before each read.
func ownedFixturesCtx(t *testing.T, pool *pgxpool.Pool) context.Context {
	t.Helper()
	ctx := context.Background()
	var userID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO leaflab_user (oidc_sub) VALUES ($1)
		 ON CONFLICT (oidc_sub) DO UPDATE SET oidc_sub = EXCLUDED.oidc_sub
		 RETURNING leaflab_user_id`, ownedFixturesSub).Scan(&userID); err != nil {
		t.Fatalf("seed fixture owner: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO board_owner_history (board_id, leaflab_user_id, full_history)
		SELECT b.board_id, $1, TRUE
		FROM board b
		WHERE NOT EXISTS (
			SELECT 1 FROM board_owner_history h
			WHERE h.board_id = b.board_id AND h.valid_to IS NULL
		)`, userID); err != nil {
		t.Fatalf("own fixture boards: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE region SET owner_leaflab_user_id = $1 WHERE owner_leaflab_user_id IS NULL`, userID); err != nil {
		t.Fatalf("own fixture regions: %v", err)
	}
	return grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: ownedFixturesSub})
}
