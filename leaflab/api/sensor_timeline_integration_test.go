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

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestGetBoardSensorTimeline_ReadsRecordedHistory(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	boardID := seedBoard(t, pool, "timeline-board")
	authCtx := fullHistoryOwnerCtx(t, pool, boardID, "timeline-viewer")
	typeID := seedSensorType(t, pool, "temperature")
	id := seedSensor(t, pool, boardID, typeID, "canopy")
	var regionID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO region (name, owner_leaflab_user_id)
		VALUES ('bench', (SELECT leaflab_user_id FROM leaflab_user WHERE oidc_sub = 'timeline-viewer'))
		RETURNING region_id`).Scan(&regionID))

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

// A sensor retired and added again under its name keeps one row, with the
// retirement as a gap. A signed-in non-owner reads the same.
func TestGetBoardSensorTimeline_RetiredThenAddedAgain(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	light := b.sensorNamed("light")
	b.refusalExec(`UPDATE board_owner_history SET full_history = TRUE WHERE board_id = $1 AND valid_to IS NULL`, b.boardID)
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	b.refusalExec(`UPDATE sensor SET registered_at = $2 WHERE sensor_id = $1`, light, day(1))
	b.refusalExec(`UPDATE sensor_name_history SET valid_from = $2 WHERE sensor_id = $1`, light, day(1))

	row := func() (*pb.SensorTimelineRow, []string) {
		res, err := b.srv.GetBoardSensorTimeline(boardRegionCallerCtx("owner-push-sub"),
			&pb.GetBoardSensorTimelineRequest{BoardId: b.boardID})
		require.NoError(t, err)
		require.Len(t, res.Sensors, 1)
		assert.Equal(t, light, res.Sensors[0].SensorId)
		var got []string
		for _, p := range res.Sensors[0].Periods {
			end := "now"
			if p.End != nil {
				end = p.End.AsTime().Format("02")
			}
			got = append(got, p.Start.AsTime().Format("02")+"-"+end)
		}
		return res.Sensors[0], got
	}

	b.retireSensor(light)
	b.refusalExec(`UPDATE sensor_retirement_history SET valid_from = $2 WHERE sensor_id = $1`, light, day(2))
	retired, periods := row()
	assert.Equal(t, pb.SensorState_SENSOR_STATE_RETIRED, retired.State)
	assert.Equal(t, []string{"01-02"}, periods)

	_, err := b.srv.AddSensorChip(b.ctx, &pb.AddSensorChipRequest{BoardId: b.boardID,
		ChipType: configpb.ChipType_CHIP_TYPE_BH1750, I2CAddress: 0x23,
		Sensors: []*pb.ChipSensorName{{Name: "light", SensorType: submitLux}}})
	require.NoError(t, err)
	b.refusalExec(`UPDATE sensor_retirement_history SET valid_to = $2 WHERE sensor_id = $1`, light, day(4))

	added, periods := row()
	assert.Equal(t, pb.SensorState_SENSOR_STATE_ACTIVE, added.State)
	assert.Equal(t, []string{"01-02", "04-now"}, periods)

	// Missing from a report: inactive, and the last bar ends when last heard.
	b.refusalExec(`INSERT INTO sensor_report_absence_history (sensor_id, valid_from) VALUES ($1, NOW())`, light)
	missing, periods := row()
	assert.Equal(t, pb.SensorState_SENSOR_STATE_INACTIVE, missing.State)
	require.NotNil(t, missing.LastHeard)
	require.Len(t, periods, 2)
	assert.Equal(t, missing.LastHeard.AsTime(), missing.Periods[1].End.AsTime())
}
