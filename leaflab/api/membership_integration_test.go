//go:build integration

package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func membershipUpsertType(t *testing.T, pool *pgxpool.Pool, name, defaultUnit string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO sensor_type (name, default_unit) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
		RETURNING sensor_type_id
	`, name, defaultUnit).Scan(&id)
	require.NoError(t, err)
	return id
}

func membershipSeedBoard(t *testing.T, pool *pgxpool.Pool, deviceID string, name *string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO board (device_id, name) VALUES ($1, $2)
		RETURNING board_id
	`, deviceID, name).Scan(&id)
	require.NoError(t, err)
	return id
}

func membershipSeedRegion(t *testing.T, pool *pgxpool.Pool, name string, parentID *int64) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO region (name, parent_region_id) VALUES ($1, $2)
		RETURNING region_id
	`, name, parentID).Scan(&id)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
		INSERT INTO region_parent_history (region_id, parent_region_id) VALUES ($1, $2)
	`, id, parentID)
	require.NoError(t, err)
	return id
}

func membershipSeedSensor(t *testing.T, pool *pgxpool.Pool, boardID, typeID int64, regionID *int64, name, unit string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO sensor (board_id, sensor_type_id, region_id, name, unit)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING sensor_id
	`, boardID, typeID, regionID, name, unit).Scan(&id)
	require.NoError(t, err)
	if regionID != nil {
		_, err = pool.Exec(context.Background(), `
			INSERT INTO sensor_region_history (sensor_id, region_id) VALUES ($1, $2)
		`, id, *regionID)
		require.NoError(t, err)
	}
	return id
}

func TestMembership_EmptyDatabase(t *testing.T) {
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	typesResp, err := srv.ListSensorTypes(ctx, &pb.ListSensorTypesRequest{})
	require.NoError(t, err)
	assert.NotNil(t, typesResp.SensorTypes)
	assert.Empty(t, typesResp.SensorTypes)

	sensorsResp, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	assert.NotNil(t, sensorsResp.Sensors)
	assert.Empty(t, sensorsResp.Sensors)
}

func TestMembership_AuthAndFilters(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())

	// Unauthenticated calls are rejected.
	_, err := srv.ListSensorTypes(ctx, &pb.ListSensorTypesRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	_, err = srv.ListSensors(ctx, &pb.ListSensorsRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	// Seed users. Alice claims the fixtures below; Bob owns nothing.
	_, err = pool.Exec(ctx, `
		INSERT INTO leaflab_user (oidc_sub, preferred_username)
		VALUES ('sub-alice', 'alice'), ('sub-bob', 'bob')
	`)
	require.NoError(t, err)

	// Seed region tree: Greenhouse -> Bench -> Tray; separate Shed.
	greenhouseID := membershipSeedRegion(t, pool, "Greenhouse", nil)
	benchID := membershipSeedRegion(t, pool, "Bench", &greenhouseID)
	trayID := membershipSeedRegion(t, pool, "Tray", &benchID)
	shedID := membershipSeedRegion(t, pool, "Shed", nil)

	// Seed boards (one named, one unnamed).
	boardAName := "Board A"
	boardA := membershipSeedBoard(t, pool, "dev-a", &boardAName)
	boardB := membershipSeedBoard(t, pool, "dev-b", nil)

	// Seed sensor types (inserted out of alphabetical order).
	tempType := membershipUpsertType(t, pool, "temperature", "degC")
	humType := membershipUpsertType(t, pool, "humidity", "pct")

	// Seed sensors:
	// s1: boardA, temperature, Tray (descendant of Greenhouse), renamed via sensor_name_history.
	s1 := membershipSeedSensor(t, pool, boardA, tempType, &trayID, "old-name", "C")
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_name_history (sensor_id, name) VALUES ($1, 'Tray Temp')
	`, s1)
	require.NoError(t, err)

	// s2: boardA, humidity, Bench (descendant of Greenhouse).
	s2 := membershipSeedSensor(t, pool, boardA, humType, &benchID, "Bench Hum", "%")

	// s3: boardB, temperature, Shed (outside Greenhouse).
	s3 := membershipSeedSensor(t, pool, boardB, tempType, &shedID, "Shed Temp", "degC")

	// s4: boardB, temperature, unplaced.
	s4 := membershipSeedSensor(t, pool, boardB, tempType, nil, "Loose Temp", "degC")

	claimAllSeededForSub(t, pool, "sub-alice")

	aliceCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "sub-alice"})
	bobCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "sub-bob"})

	// ListSensorTypes returns alphabetically sorted distinct types present on sensors.
	typesResp, err := srv.ListSensorTypes(aliceCtx, &pb.ListSensorTypesRequest{})
	require.NoError(t, err)
	assert.Equal(t, []string{"humidity", "temperature"}, typesResp.SensorTypes)

	// Bob owns no boards or regions, so he sees no types and no sensors.
	bobTypes, err := srv.ListSensorTypes(bobCtx, &pb.ListSensorTypesRequest{})
	require.NoError(t, err)
	assert.Empty(t, bobTypes.SensorTypes)
	bobSensors, err := srv.ListSensors(bobCtx, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	assert.Empty(t, bobSensors.Sensors)

	// Unfiltered ListSensors returns all 4 sensors with expected metadata & canonical units.
	allResp, err := srv.ListSensors(aliceCtx, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	require.Len(t, allResp.Sensors, 4)
	byID := make(map[int64]*pb.SensorSummary, len(allResp.Sensors))
	for _, s := range allResp.Sensors {
		byID[s.SensorId] = s
	}
	assert.Equal(t, "Tray Temp", byID[s1].SensorName)
	assert.Equal(t, "Board A", byID[s1].BoardName)
	assert.Equal(t, "degC", byID[s1].Unit)
	assert.Equal(t, "Greenhouse / Bench / Tray", byID[s1].CurrentLocationPath)

	assert.Equal(t, "Bench Hum", byID[s2].SensorName)
	assert.Equal(t, "pct", byID[s2].Unit)
	assert.Equal(t, "Greenhouse / Bench", byID[s2].CurrentLocationPath)

	assert.Equal(t, "", byID[s3].BoardName)
	assert.Equal(t, "Shed", byID[s3].CurrentLocationPath)

	assert.Equal(t, "", byID[s4].CurrentLocationPath)

	// Region filter includes descendants (Greenhouse -> s1 in Tray, s2 in Bench) and excludes Shed/unplaced.
	regResp, err := srv.ListSensors(aliceCtx, &pb.ListSensorsRequest{RegionId: &greenhouseID})
	require.NoError(t, err)
	require.Len(t, regResp.Sensors, 2)
	gotIDs := []int64{regResp.Sensors[0].SensorId, regResp.Sensors[1].SensorId}
	assert.ElementsMatch(t, []int64{s1, s2}, gotIDs)

	// Board filter returns only boardB sensors.
	boardResp, err := srv.ListSensors(aliceCtx, &pb.ListSensorsRequest{BoardId: &boardB})
	require.NoError(t, err)
	require.Len(t, boardResp.Sensors, 2)
	assert.ElementsMatch(t, []int64{s3, s4}, []int64{boardResp.Sensors[0].SensorId, boardResp.Sensors[1].SensorId})

	// Sensor type + region combined filter narrows to s1 only.
	temp := "temperature"
	comboResp, err := srv.ListSensors(aliceCtx, &pb.ListSensorsRequest{
		RegionId:   &greenhouseID,
		SensorType: &temp,
	})
	require.NoError(t, err)
	require.Len(t, comboResp.Sensors, 1)
	assert.Equal(t, s1, comboResp.Sensors[0].SensorId)

	// Non-matching filter returns empty slice, not error.
	unknown := "co2_nonexistent"
	emptyResp, err := srv.ListSensors(aliceCtx, &pb.ListSensorsRequest{SensorType: &unknown})
	require.NoError(t, err)
	assert.NotNil(t, emptyResp.Sensors)
	assert.Empty(t, emptyResp.Sensors)
}
