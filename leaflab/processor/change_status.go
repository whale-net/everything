package main

// Advancing submitted sensor changes from what the board reports and reads, and
// telling listeners about it.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/leaflab/sensorchange"
)

// ReportedWiring is one stored sensor as a manifest reports it.
type ReportedWiring struct {
	SensorID  int64
	Name      string
	TypeName  string
	ChipModel string // "" = not reported
	HW        *HardwareAddress
}

// matches reports whether the report is sensor s wired as record asks.
func (w ReportedWiring) matches(s sensorchange.Sensor, chip string, address uint32, mux []MuxHop) bool {
	if s.SensorID != nil {
		if *s.SensorID != w.SensorID {
			return false
		}
	} else if s.Name != w.Name {
		return false
	}
	return s.TypeName == w.TypeName &&
		(w.ChipModel == "" || strings.EqualFold(w.ChipModel, chip)) &&
		w.HW != nil && w.HW.I2CAddress == address && slices.Equal(w.HW.muxHops(), mux)
}

// MarkChangesReported stamps reported_at on each live-able change whose every
// sensor the board reports as requested, and fills in sensor_ids as they become
// known. It returns whether any change was updated.
func (r *Repository) MarkChangesReported(ctx context.Context, boardID int64, reported []ReportedWiring, at time.Time) (bool, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin change report tx for board %d: %w", boardID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	rows, err := tx.Query(ctx, `
		SELECT c.sensor_change_id, c.chip_type, c.i2c_address, c.mux_path, c.sensors
		FROM sensor_change c
		WHERE c.board_id = $1 AND c.reported_at IS NULL AND c.accepted IS DISTINCT FROM FALSE
		  AND NOT `+desiredstate.SupersededChangeSQL+`
		ORDER BY c.sensor_change_id
		FOR UPDATE OF c
	`, boardID)
	if err != nil {
		return false, fmt.Errorf("list unreported changes of board %d: %w", boardID, err)
	}
	type pending struct {
		ID      int64
		Chip    string
		Address int32
		Mux     []byte
		Sensors []byte
	}
	changes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pending])
	if err != nil {
		return false, fmt.Errorf("scan unreported changes of board %d: %w", boardID, err)
	}

	updated := false
	for _, c := range changes {
		var mux []MuxHop
		var sensors []sensorchange.Sensor
		if err := json.Unmarshal(c.Mux, &mux); err != nil {
			return false, fmt.Errorf("unmarshal mux_path of change %d: %w", c.ID, err)
		}
		if err := json.Unmarshal(c.Sensors, &sensors); err != nil {
			return false, fmt.Errorf("unmarshal sensors of change %d: %w", c.ID, err)
		}
		matched, identified := 0, false
		for i, s := range sensors {
			j := slices.IndexFunc(reported, func(w ReportedWiring) bool {
				return w.matches(s, c.Chip, uint32(c.Address), mux)
			})
			if j < 0 {
				continue
			}
			matched++
			if s.SensorID == nil {
				sensors[i].SensorID, identified = &reported[j].SensorID, true
			}
		}
		var reportedAt *time.Time
		if len(sensors) > 0 && matched == len(sensors) {
			reportedAt = &at
		}
		if reportedAt == nil && !identified {
			continue
		}
		sensorsJSON, err := json.Marshal(sensors)
		if err != nil {
			return false, fmt.Errorf("marshal sensors of change %d: %w", c.ID, err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE sensor_change SET sensors = $2::jsonb, reported_at = $3 WHERE sensor_change_id = $1
		`, c.ID, string(sensorsJSON), reportedAt); err != nil {
			return false, fmt.Errorf("mark change %d reported: %w", c.ID, err)
		}
		updated = true
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit change report tx for board %d: %w", boardID, err)
	}
	return updated, nil
}

// MarkFirstReading stamps first_reading_at on each reported change for which
// every sensor has now been read since the report. at is the time of a reading
// of sensorID already written. It returns whether any change was updated.
func (r *Repository) MarkFirstReading(ctx context.Context, sensorID int64, at time.Time) (bool, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE sensor_change c SET first_reading_at = $2
		FROM sensor s
		WHERE s.sensor_id = $1 AND c.board_id = s.board_id
		  AND c.reported_at <= $2 AND c.first_reading_at IS NULL
		  AND c.accepted IS DISTINCT FROM FALSE
		  AND c.sensors @> jsonb_build_array(jsonb_build_object('sensor_id', $1::bigint))
		  AND NOT EXISTS (
		      SELECT 1 FROM jsonb_array_elements(c.sensors) o
		      WHERE (o->>'sensor_id')::bigint <> $1
		        AND NOT EXISTS (SELECT 1 FROM sensor_reading sr
		                        WHERE sr.sensor_id = (o->>'sensor_id')::bigint
		                          AND sr.recorded_at >= c.reported_at))
		  AND NOT `+desiredstate.SupersededChangeSQL+`
	`, sensorID, at)
	if err != nil {
		return false, fmt.Errorf("mark first reading of sensor %d: %w", sensorID, err)
	}
	return tag.RowsAffected() > 0, nil
}

// publishBoardEvent tells listeners to re-read the board. A lost event is only
// logged: the stored state is unaffected.
func (h *MessageHandler) publishBoardEvent(ctx context.Context, boardID int64, kind sensorchange.BoardEventKind) {
	if h.events == nil {
		return
	}
	err := h.events.Publish(ctx, sensorchange.EventsExchange, sensorchange.BoardEventTopic(boardID),
		sensorchange.BoardEvent{BoardID: boardID, Kind: kind})
	if err != nil {
		h.logger.Warn("failed to publish board event", "board_id", boardID, "kind", kind, "err", err)
	}
}

// noteReport records what the board reports and returns whether it differs from
// its previous report to this process. A differing report makes each sensor's
// next reading a first one.
func (h *MessageHandler) noteReport(boardID int64, reported []ReportedWiring) bool {
	var b strings.Builder
	for _, w := range reported {
		fmt.Fprintf(&b, "%d %q %s %q %s;", w.SensorID, w.Name, w.TypeName, w.ChipModel, positionKey(w.HW))
	}
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	if last, ok := h.reports[boardID]; ok && last == b.String() {
		return false
	}
	h.reports[boardID] = b.String()
	for _, w := range reported {
		delete(h.read, w.SensorID)
	}
	return true
}

// afterReading advances changes waiting on a reading and announces a sensor's
// first one. The reading is already written, so a failure is not returned: the
// sensor's next reading tries again.
func (h *MessageHandler) afterReading(ctx context.Context, info SensorInfo, at time.Time) {
	advanced, err := h.repo.MarkFirstReading(ctx, info.SensorID, at)
	if err != nil {
		h.logger.Error("failed to mark first reading of a sensor change", "sensor_id", info.SensorID, "err", err)
	}
	if h.noteReading(info.SensorID) {
		h.publishBoardEvent(ctx, info.BoardID, sensorchange.EventFirstReading)
	}
	if advanced {
		h.publishBoardEvent(ctx, info.BoardID, sensorchange.EventChangeStatus)
	}
}

// noteReading returns whether this is the sensor's first reading since this
// process started or the sensor was last reported anew.
func (h *MessageHandler) noteReading(sensorID int64) bool {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	first := !h.read[sensorID]
	h.read[sensorID] = true
	return first
}
