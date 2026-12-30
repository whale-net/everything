//go:build integration

// Real-Postgres coverage for the sensor timeline read.
package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func TestGetBoardSensorTimeline_ReadsRecordedHistory(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	seedLeafLabUser(t, pool, "timeline-viewer")
	authCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "timeline-viewer"})

	boardID := seedBoard(t, pool, "timeline-board")
	typeID := seedSensorType(t, pool, "temperature")
	id := seedSensor(t, pool, boardID, typeID, "canopy")
	var regionID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO region (name) VALUES ('bench') RETURNING region_id`).Scan(&regionID))

	exec := func(sql string, args ...any) {
		_, err := pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	exec(`UPDATE sensor SET registered_at = $2 WHERE sensor_id = $1`, id, day(1))
	// Replaces the open row seedSensor records.
	exec(`DELETE FROM sensor_name_history WHERE sensor_id = $1`, id)
	exec(`INSERT INTO sensor_name_history (sensor_id, name, valid_from, valid_to)
		VALUES ($1, 'air', $2, $3), ($1, 'canopy', $3, NULL)`, id, day(1), day(2))
	exec(`INSERT INTO sensor_hw_history (sensor_id, i2c_address, mux_path, valid_from)
		VALUES ($1, 68, '[{"muxAddress":112,"muxChannel":3}]', $2)`, id, day(1))
	exec(`INSERT INTO sensor_region_history (sensor_id, region_id, valid_from) VALUES ($1, $2, $3)`,
		id, regionID, day(3))
	exec(`INSERT INTO sensor_retirement_history (sensor_id, valid_from, valid_to) VALUES ($1, $2, $3)`,
		id, day(4), day(5))
	exec(`INSERT INTO sensor_report_absence_history (sensor_id, valid_from, valid_to) VALUES ($1, $2, $3)`,
		id, day(6), day(7))

	res, err := srv.GetBoardSensorTimeline(authCtx, &pb.GetBoardSensorTimelineRequest{BoardId: boardID})
	require.NoError(t, err)
	require.Len(t, res.Sensors, 1)
	var got []string
	for _, p := range res.Sensors[0].Periods {
		end := "now"
		if p.End != nil {
			end = p.End.AsTime().Format("02")
		}
		assert.Equal(t, uint32(68), p.GetI2CAddress())
		require.Len(t, p.MuxPath, 1)
		got = append(got, p.SensorName+"/"+p.RegionName+" "+p.Start.AsTime().Format("02")+"-"+end)
	}
	assert.Equal(t, []string{
		"air/ 01-02", "canopy/ 02-03", "canopy/bench 03-04", "canopy/bench 05-06", "canopy/bench 07-now",
	}, got)

	_, err = srv.GetBoardSensorTimeline(authCtx, &pb.GetBoardSensorTimelineRequest{BoardId: boardID + 1000})
	assert.Equal(t, codes.NotFound, status.Code(err))
}
