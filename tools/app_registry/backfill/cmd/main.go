// Command backfill records platforms, SHA-256s and the legacy storage prefix
// for binary artifact versions published before M4. Idempotent; safe to re-run.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/tools/app_registry/backfill"
	"github.com/whale-net/everything/tools/app_registry/server/repository/postgres"
)

func main() {
	if err := run(); err != nil {
		slog.Error("backfill failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	dbURL := os.Getenv("PG_DATABASE_URL")
	if dbURL == "" {
		return fmt.Errorf("PG_DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	client, err := s3.NewClient(ctx, s3.Config{
		Bucket:    os.Getenv("RELEASE_TOOLS_S3_BUCKET"),
		Endpoint:  os.Getenv("RELEASE_TOOLS_S3_ENDPOINT"),
		Region:    os.Getenv("RELEASE_TOOLS_S3_REGION"),
		AccessKey: os.Getenv("RELEASE_TOOLS_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("RELEASE_TOOLS_S3_SECRET_KEY"),
	})
	if err != nil {
		return fmt.Errorf("construct S3 client: %w", err)
	}

	reg := postgres.NewRepository(pool)
	targets, err := backfill.ListTargets(ctx, reg)
	if err != nil {
		return err
	}
	if os.Getenv("BACKFILL_MODE") == "cas" {
		cres, err := backfill.RunCAS(ctx, reg.Artifacts(), backfill.S3Store{Client: client}, targets)
		if err != nil {
			return err
		}
		if cres.Failed > 0 {
			return fmt.Errorf("cas backfill: %d rows failed", cres.Failed)
		}
		return nil
	}
	res, err := backfill.Run(ctx, reg.Artifacts(), backfill.S3Store{Client: client}, targets)
	slog.Info("backfill finished", "targets", len(targets), "backfilled", res.Backfilled, "skipped", res.Skipped, "missing", res.Missing)
	return err
}
