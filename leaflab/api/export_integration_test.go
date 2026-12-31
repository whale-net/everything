//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

type integrationExportStream struct {
	grpc.ServerStream
	ctx    context.Context
	chunks []*pb.ExportReadingsChunk
}

func (s *integrationExportStream) Context() context.Context { return s.ctx }

func (s *integrationExportStream) Send(chunk *pb.ExportReadingsChunk) error {
	s.chunks = append(s.chunks, chunk)
	return nil
}

func (s *integrationExportStream) payload() []byte {
	var b bytes.Buffer
	for _, c := range s.chunks {
		b.Write(c.Payload)
	}
	return b.Bytes()
}

func TestExportReadings_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	startedAt := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.now = func() time.Time { return startedAt }

	var userID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO leaflab_user (oidc_sub, display_name, email)
		VALUES ('secret-sub-value', 'Alice Owner', 'alice-secret@example.com')
		RETURNING leaflab_user_id
	`).Scan(&userID))

	var regionID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO region (name, owner_leaflab_user_id)
		VALUES ('Greenhouse', $1)
		RETURNING region_id
	`, userID).Scan(&regionID))
	_, err := pool.Exec(ctx, `
		INSERT INTO region_parent_history (region_id, parent_region_id, valid_from)
		VALUES ($1, NULL, $2)
	`, regionID, startedAt.Add(-24*time.Hour))
	require.NoError(t, err)

	var boardID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO board (device_id, name)
		VALUES ('exp-board-1', 'Export Bench')
		RETURNING board_id
	`).Scan(&boardID))

	_, err = pool.Exec(ctx, `
		INSERT INTO board_owner_history (board_id, leaflab_user_id, full_history)
		VALUES ($1, $2, TRUE)
	`, boardID, userID)
	require.NoError(t, err, "own export board")

	var typeID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO sensor_type (name, default_unit)
		VALUES ('export_temp', 'C')
		ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
		RETURNING sensor_type_id
	`).Scan(&typeID))

	var sensorID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO sensor (board_id, sensor_type_id, name, unit)
		VALUES ($1, $2, 'Bench Temp', 'C')
		RETURNING sensor_id
	`, boardID, typeID).Scan(&sensorID))

	// Valid reading inside window, invalid reading inside window, reading after startedAt.
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, region_id, recorded_at, value, valid, uptime_s)
		VALUES
			($1, $2, $3, 22.5, TRUE, 1),
			($1, $2, $4, -999.0, FALSE, 2),
			($1, $2, $5, 99.0, TRUE, 3)
	`, sensorID, regionID,
		startedAt.Add(-10*time.Minute),
		startedAt.Add(-5*time.Minute),
		startedAt.Add(5*time.Second),
	)
	require.NoError(t, err)

	authCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{
		Issuer:  "https://issuer.example",
		Subject: "secret-sub-value",
	})

	stream := &integrationExportStream{ctx: authCtx}
	err = srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{regionID}},
		From:   timestamppb.New(startedAt.Add(-time.Hour)),
		To:     timestamppb.New(startedAt.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}, stream)
	require.NoError(t, err)
	require.NotEmpty(t, stream.chunks)
	assert.Equal(t, startedAt, stream.chunks[0].End.AsTime())

	rawCSV := string(stream.payload())
	assert.NotContains(t, rawCSV, "alice-secret@example.com")
	assert.NotContains(t, rawCSV, "secret-sub-value")

	records, err := csv.NewReader(bytes.NewReader(stream.payload())).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 3) // header + valid + invalid (future reading excluded)
	assert.Equal(t, exportColumns, records[0])
	assert.Equal(t, "22.5", records[1][1])
	assert.Equal(t, "Greenhouse", records[1][8])
	assert.Equal(t, "Alice Owner", records[1][10])
	assert.Equal(t, "false", records[1][11])
	assert.Equal(t, "-999", records[2][1])
	assert.Equal(t, "true", records[2][11])

	// Audit row persisted in leaflab_export_audit.
	var outcome string
	var rowCount int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT outcome, row_count
		FROM leaflab_export_audit
		ORDER BY requested_at DESC
		LIMIT 1
	`).Scan(&outcome, &rowCount))
	assert.Equal(t, "ok", outcome)
	assert.Equal(t, int64(2), rowCount)
}
