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

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// exportOwnerSeed is the two-owner fixture: alice owns board A from ownedFrom
// (its history before that belongs to nobody she can see), bob owns board B in full.
type exportOwnerSeed struct {
	alice, bob             int64
	regionAlice, regionBob int64
	boardA, boardB         int64
	sensorA, sensorB       int64
	ownedFrom              time.Time
}

func seedExportOwnerFixture(t *testing.T, pool *pgxpool.Pool) exportOwnerSeed {
	t.Helper()
	ctx := context.Background()
	s := exportOwnerSeed{ownedFrom: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}

	insertUser := func(sub, name string) int64 {
		var id int64
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO leaflab_user (oidc_sub, display_name, email)
			VALUES ($1, $2, $3) RETURNING leaflab_user_id
		`, sub, name, sub+"@example.com").Scan(&id))
		return id
	}
	insertRegion := func(name string, owner int64) int64 {
		var id int64
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO region (name, owner_leaflab_user_id) VALUES ($1, $2) RETURNING region_id
		`, name, owner).Scan(&id))
		return id
	}
	insertBoard := func(device string, owner int64, validFrom time.Time, fullHistory bool) int64 {
		var id int64
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO board (device_id, name) VALUES ($1, $2) RETURNING board_id
		`, device, device).Scan(&id))
		_, err := pool.Exec(ctx, `
			INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, full_history)
			VALUES ($1, $2, $3, $4)
		`, id, owner, validFrom, fullHistory)
		require.NoError(t, err)
		return id
	}
	insertSensor := func(board int64, name string) int64 {
		var typeID, id int64
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO sensor_type (name, default_unit) VALUES ('owner_temp', 'C')
			ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
			RETURNING sensor_type_id
		`).Scan(&typeID))
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO sensor (board_id, sensor_type_id, name, unit)
			VALUES ($1, $2, $3, 'C') RETURNING sensor_id
		`, board, typeID, name).Scan(&id))
		return id
	}

	s.alice = insertUser("exp-owner-alice", "Alice Owner")
	s.bob = insertUser("exp-owner-bob", "Bob Owner")
	s.regionAlice = insertRegion("Alice Shed", s.alice)
	s.regionBob = insertRegion("Bob Barn", s.bob)
	s.boardA = insertBoard("exp-own-a", s.alice, s.ownedFrom, false)
	s.boardB = insertBoard("exp-own-b", s.bob, s.ownedFrom.Add(-time.Hour), true)
	s.sensorA = insertSensor(s.boardA, "Alice Temp")
	s.sensorB = insertSensor(s.boardB, "Bob Temp")

	// Readings: A before alice's window, A in window placed in bob's region,
	// A in window placed in her own region, and one of bob's readings.
	_, err := pool.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, region_id, recorded_at, value, valid, uptime_s)
		VALUES
			($1, $2, $3, 1.0, TRUE, 1),
			($1, $2, $4, 2.0, TRUE, 2),
			($1, $5, $6, 3.0, TRUE, 3),
			($7, $2, $8, 4.0, TRUE, 4)
	`, s.sensorA, s.regionBob, s.ownedFrom.Add(-30*time.Minute), s.ownedFrom.Add(10*time.Minute),
		s.regionAlice, s.ownedFrom.Add(20*time.Minute),
		s.sensorB, s.ownedFrom.Add(15*time.Minute))
	require.NoError(t, err)
	return s
}

func exportOwnerCtx(sub string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  "https://issuer.example",
		Subject: sub,
	})
}

func runExportOwnerIntegration(t *testing.T, pool *pgxpool.Pool, sub string, filter *pb.ReadingFilter) (*integrationExportStream, error) {
	t.Helper()
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	startedAt := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	srv.now = func() time.Time { return startedAt }
	stream := &integrationExportStream{ctx: exportOwnerCtx(sub)}
	err := srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: filter,
		From:   timestamppb.New(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)),
		To:     timestamppb.New(startedAt),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}, stream)
	return stream, err
}

// Alice's export holds only her board's rows from her ownership start, and leaves
// the location columns empty for a reading placed in bob's region.
func TestExportReadings_OwnerWindowAndLocationIntegration(t *testing.T) {
	pool := newLeafLabTestPool(t)
	s := seedExportOwnerFixture(t, pool)

	stream, err := runExportOwnerIntegration(t, pool, "exp-owner-alice", &pb.ReadingFilter{BoardIds: []int64{s.boardA}})
	require.NoError(t, err)
	records, err := csv.NewReader(bytes.NewReader(stream.payload())).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 3, "header + the two readings from her ownership start")
	assert.Equal(t, exportColumns, records[0])

	// Reading placed in bob's region: location and owner blank, row kept.
	assert.Equal(t, "2", records[1][1])
	assert.Equal(t, "", records[1][8], "location_path of another owner's region is empty")
	assert.Equal(t, "", records[1][10], "owner_display_name of another owner's region is empty")
	// Reading placed in her own region: location and owner shown.
	assert.Equal(t, "3", records[2][1])
	assert.Equal(t, "Alice Shed", records[2][8])
	assert.Equal(t, "Alice Owner", records[2][10])
}

// Bob's board id, sensor id and region are NotFound to alice, and her own sensor
// is NotFound to bob, even when the same filter names an owned id.
func TestExportReadings_OtherOwnersNamedIDsIntegration(t *testing.T) {
	pool := newLeafLabTestPool(t)
	s := seedExportOwnerFixture(t, pool)

	cases := []struct {
		name   string
		sub    string
		filter *pb.ReadingFilter
	}{
		{"alice names bob's sensor", "exp-owner-alice", &pb.ReadingFilter{SensorIds: []int64{s.sensorB}}},
		{"alice names bob's board", "exp-owner-alice", &pb.ReadingFilter{BoardIds: []int64{s.boardB}}},
		{"alice names bob's region", "exp-owner-alice", &pb.ReadingFilter{RegionIds: []int64{s.regionBob}}},
		{"alice mixes her sensor with bob's", "exp-owner-alice", &pb.ReadingFilter{SensorIds: []int64{s.sensorA, s.sensorB}}},
		{"bob names alice's sensor", "exp-owner-bob", &pb.ReadingFilter{SensorIds: []int64{s.sensorA}}},
		{"unknown sign-in names alice's sensor", "exp-owner-stranger", &pb.ReadingFilter{SensorIds: []int64{s.sensorA}}},
		{"unknown sign-in names alice's board", "exp-owner-stranger", &pb.ReadingFilter{BoardIds: []int64{s.boardA}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := runExportOwnerIntegration(t, pool, tc.sub, tc.filter)
			require.Error(t, err)
			assert.Equal(t, codes.NotFound, status.Code(err))
			assert.Empty(t, stream.chunks)
		})
	}

	var outcome string
	require.NoError(t, pool.QueryRow(context.Background(), `
		SELECT outcome FROM leaflab_export_audit ORDER BY requested_at DESC LIMIT 1
	`).Scan(&outcome))
	assert.Equal(t, "invalid", outcome)
}

// An admin who owns none of the rows gets the same NotFound and no rows.
func TestExportReadings_AdminNonOwnerIntegration(t *testing.T) {
	pool := newLeafLabTestPool(t)
	s := seedExportOwnerFixture(t, pool)
	var adminID int64
	require.NoError(t, pool.QueryRow(context.Background(), `
		INSERT INTO leaflab_user (oidc_sub, display_name) VALUES ('exp-owner-admin', 'Admin') RETURNING leaflab_user_id
	`).Scan(&adminID))
	_, err := pool.Exec(context.Background(), `INSERT INTO leaflab_user_role (leaflab_user_id, role) VALUES ($1, 'admin')`, adminID)
	require.NoError(t, err)

	for _, filter := range []*pb.ReadingFilter{
		{SensorIds: []int64{s.sensorA}},
		{BoardIds: []int64{s.boardA}},
		{RegionIds: []int64{s.regionAlice}},
	} {
		stream, err := runExportOwnerIntegration(t, pool, "exp-owner-admin", filter)
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
		assert.Empty(t, stream.chunks)
	}
}

// A caller who owns no boards but owns a region gets a header-only file, audited ok.
func TestExportReadings_NoBoardsHeaderOnlyIntegration(t *testing.T) {
	pool := newLeafLabTestPool(t)
	seedExportOwnerFixture(t, pool)
	var carolID int64
	require.NoError(t, pool.QueryRow(context.Background(), `
		INSERT INTO leaflab_user (oidc_sub, display_name) VALUES ('exp-owner-carol', 'Carol Shed') RETURNING leaflab_user_id
	`).Scan(&carolID))
	var carolRegion int64
	require.NoError(t, pool.QueryRow(context.Background(), `
		INSERT INTO region (name, owner_leaflab_user_id) VALUES ('Carol Loft', $1) RETURNING region_id
	`, carolID).Scan(&carolRegion))

	stream, err := runExportOwnerIntegration(t, pool, "exp-owner-carol", &pb.ReadingFilter{RegionIds: []int64{carolRegion}})
	require.NoError(t, err)
	records, err := csv.NewReader(bytes.NewReader(stream.payload())).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, exportColumns, records[0])
}
