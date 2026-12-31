//go:build integration

package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func TestDiscovery_OwnerDisplayNameAndFullPath(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.Default())

	var aliceID, bobID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO leaflab_user (oidc_sub, display_name, email)
		VALUES ('sub-alice-disc', 'Alice Gardener', 'alice@example.com')
		RETURNING leaflab_user_id
	`).Scan(&aliceID))
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO leaflab_user (oidc_sub, display_name, email)
		VALUES ('sub-bob-disc', NULL, 'bob@example.com')
		RETURNING leaflab_user_id
	`).Scan(&bobID))

	var rootID, childID, child2ID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO region (name, parent_region_id, owner_leaflab_user_id)
		VALUES ('Greenhouse', NULL, $1) RETURNING region_id
	`, aliceID).Scan(&rootID))
	_, err := pool.Exec(ctx, `INSERT INTO region_parent_history (region_id, parent_region_id) VALUES ($1, NULL)`, rootID)
	require.NoError(t, err)

	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO region (name, parent_region_id, owner_leaflab_user_id)
		VALUES ('Bench North', $1, $2) RETURNING region_id
	`, rootID, bobID).Scan(&childID))
	_, err = pool.Exec(ctx, `INSERT INTO region_parent_history (region_id, parent_region_id) VALUES ($1, $2)`, childID, rootID)
	require.NoError(t, err)

	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO region (name, parent_region_id, owner_leaflab_user_id)
		VALUES ('bench south', $1, $2) RETURNING region_id
	`, rootID, aliceID).Scan(&child2ID))
	_, err = pool.Exec(ctx, `INSERT INTO region_parent_history (region_id, parent_region_id) VALUES ($1, $2)`, child2ID, rootID)
	require.NoError(t, err)

	userCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "sub-alice-disc"})

	// Full tree carries owner display_name (never email/sub) and full_path.
	fullResp, err := srv.GetRegionTree(userCtx, &pb.GetRegionTreeRequest{RootRegionId: 0})
	require.NoError(t, err)
	require.Len(t, fullResp.Regions, 1)
	assert.Equal(t, "Alice Gardener", fullResp.Regions[0].OwnerDisplayName)
	assert.Equal(t, "Greenhouse", fullResp.Regions[0].FullPath)
	// Bench North belongs to Bob, so Alice does not see it.
	require.Len(t, fullResp.Regions[0].Children, 1)
	child := fullResp.Regions[0].Children[0]
	assert.Equal(t, child2ID, child.RegionId)
	assert.Equal(t, "Alice Gardener", child.OwnerDisplayName)
	assert.Equal(t, "Greenhouse / bench south", child.FullPath)

	// Bob sees his own Bench North as top level, with no trace of Alice's Greenhouse.
	bobCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "sub-bob-disc"})
	bobResp, err := srv.GetRegionTree(bobCtx, &pb.GetRegionTreeRequest{RootRegionId: 0})
	require.NoError(t, err)
	require.Len(t, bobResp.Regions, 1)
	assert.Equal(t, childID, bobResp.Regions[0].RegionId)
	assert.Equal(t, "Bench North", bobResp.Regions[0].FullPath)
	// User with NULL display_name returns empty string, never email.
	assert.Equal(t, "", bobResp.Regions[0].OwnerDisplayName)

	// Drill-down still reports full_path from the tree root.
	drillResp, err := srv.GetRegionTree(userCtx, &pb.GetRegionTreeRequest{RootRegionId: child2ID})
	require.NoError(t, err)
	require.Len(t, drillResp.Regions, 1)
	assert.Equal(t, "Greenhouse / bench south", drillResp.Regions[0].FullPath)

	// Case-insensitive name_query returns all matching locations flat.
	qResp, err := srv.GetRegionTree(userCtx, &pb.GetRegionTreeRequest{NameQuery: "BENCH"})
	require.NoError(t, err)
	require.Len(t, qResp.Regions, 1)
	assert.Equal(t, "Greenhouse / bench south", qResp.Regions[0].FullPath)

	// Unmatched query returns empty list.
	emptyResp, err := srv.GetRegionTree(userCtx, &pb.GetRegionTreeRequest{NameQuery: "attic"})
	require.NoError(t, err)
	assert.NotNil(t, emptyResp.Regions)
	assert.Empty(t, emptyResp.Regions)
}

func TestDiscovery_ListSensors_MovedSensorExcludedAndNameQuery(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.Default())

	_, err := pool.Exec(ctx, `
		INSERT INTO leaflab_user (oidc_sub, display_name)
		VALUES ('sub-mover', 'Mover')
	`)
	require.NoError(t, err)

	roomA := membershipSeedRegion(t, pool, "Room A", nil)
	roomB := membershipSeedRegion(t, pool, "Room B", nil)
	boardName := "Board Move"
	boardID := membershipSeedBoard(t, pool, "dev-move", &boardName)
	tempType := membershipUpsertType(t, pool, "temperature", "degC")

	// Seed sensor initially in Room A, then move it to Room B (closing Room A row).
	sensorID := membershipSeedSensor(t, pool, boardID, tempType, &roomA, "Roving Temp", "degC")
	_, err = pool.Exec(ctx, `
		UPDATE sensor_region_history SET valid_to = NOW() WHERE sensor_id = $1 AND valid_to IS NULL
	`, sensorID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_region_history (sensor_id, region_id) VALUES ($1, $2)
	`, sensorID, roomB)
	require.NoError(t, err)

	claimAllSeededForSub(t, pool, "sub-mover")

	userCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "sub-mover"})

	// M10-N2: sensor since moved away from Room A must NOT be listed under Room A.
	respA, err := srv.ListSensors(userCtx, &pb.ListSensorsRequest{RegionId: &roomA})
	require.NoError(t, err)
	assert.Empty(t, respA.Sensors)

	// Sensor IS listed under Room B with region_id and current_location_path set.
	respB, err := srv.ListSensors(userCtx, &pb.ListSensorsRequest{RegionId: &roomB})
	require.NoError(t, err)
	require.Len(t, respB.Sensors, 1)
	assert.Equal(t, sensorID, respB.Sensors[0].SensorId)
	require.NotNil(t, respB.Sensors[0].RegionId)
	assert.Equal(t, roomB, *respB.Sensors[0].RegionId)
	assert.Equal(t, "Room B", respB.Sensors[0].CurrentLocationPath)

	// Case-insensitive name_query matches Roving Temp.
	q := "roving"
	respQ, err := srv.ListSensors(userCtx, &pb.ListSensorsRequest{NameQuery: &q})
	require.NoError(t, err)
	require.Len(t, respQ.Sensors, 1)
	assert.Equal(t, sensorID, respQ.Sensors[0].SensorId)

	// Unmatched name_query returns empty non-nil list.
	miss := "does-not-exist"
	respMiss, err := srv.ListSensors(userCtx, &pb.ListSensorsRequest{NameQuery: &miss})
	require.NoError(t, err)
	assert.NotNil(t, respMiss.Sensors)
	assert.Empty(t, respMiss.Sensors)
}
