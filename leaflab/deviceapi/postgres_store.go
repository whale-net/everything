package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store over the leaflab database.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

func (p *PostgresStore) Enrol(ctx context.Context, req EnrolRequest, now time.Time) (int64, error) {
	return 0, errors.New("not implemented")
}
