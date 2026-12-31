// Package desiredstate reads and writes owner-wanted sensor state and sensor
// retirement, shared by leaflab-api and leaflab-processor.
package desiredstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"google.golang.org/protobuf/encoding/protojson"
)

// Querier is satisfied by both *pgxpool.Pool and pgx.Tx, so a caller can make
// these writes atomic with its own.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// StaleVersion is the ack reason that rejects a version number, not a change.
const StaleVersion = "stale_version"

// RecordChanges opens a row per change, closing the one it supersedes for the
// same sensor and field. Run it in a transaction.
func RecordChanges(ctx context.Context, q Querier, boardID int64, changes []configcompose.DesiredChange) error {
	return recordChanges(ctx, q, boardID, nil, changes)
}

// RecordSubmittedChanges is RecordChanges for the wanted values of one
// sensor_change.
func RecordSubmittedChanges(ctx context.Context, q Querier, boardID, sensorChangeID int64, changes []configcompose.DesiredChange) error {
	return recordChanges(ctx, q, boardID, &sensorChangeID, changes)
}

// Supersede closes open changes that a later one replaces under another target
// key, such as the add of a sensor that is moved before the board reports it.
func Supersede(ctx context.Context, q Querier, boardID int64, changeIDs []int64) error {
	if _, err := q.Exec(ctx, `
		UPDATE sensor_desired_change SET valid_to = NOW()
		WHERE board_id = $1 AND sensor_desired_change_id = ANY($2) AND valid_to IS NULL
	`, boardID, changeIDs); err != nil {
		return fmt.Errorf("supersede changes on board %d: %w", boardID, err)
	}
	return nil
}

// ClearPendingChanges closes every open owner change on the board. Pending
// state of the outgoing owner never carries over to the next one.
func ClearPendingChanges(ctx context.Context, q Querier, boardID int64) error {
	if _, err := q.Exec(ctx, `
		UPDATE sensor_desired_change SET valid_to = NOW()
		WHERE board_id = $1 AND valid_to IS NULL
	`, boardID); err != nil {
		return fmt.Errorf("clear pending changes of board %d: %w", boardID, err)
	}
	return nil
}

func recordChanges(ctx context.Context, q Querier, boardID int64, sensorChangeID *int64, changes []configcompose.DesiredChange) error {
	for _, c := range changes {
		if c.Field == configcompose.FieldAdd {
			if err := unretireNamed(ctx, q, boardID, c.Value); err != nil {
				return err
			}
		}
		target := configcompose.HardwareKey(c.Value)
		if c.SensorID != nil {
			target = fmt.Sprintf("sensor:%d", *c.SensorID)
		}
		value, err := protojson.Marshal(c.Value)
		if err != nil {
			return fmt.Errorf("marshal %s change: %w", c.Field, err)
		}
		if _, err := q.Exec(ctx, `
			UPDATE sensor_desired_change SET valid_to = NOW()
			WHERE board_id = $1 AND target_key = $2 AND field = $3 AND valid_to IS NULL
		`, boardID, target, c.Field); err != nil {
			return fmt.Errorf("supersede %s change on board %d: %w", c.Field, boardID, err)
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO sensor_desired_change (board_id, sensor_id, target_key, field, value, sensor_change_id)
			VALUES ($1, $2, $3, $4, $5::jsonb, $6)
		`, boardID, c.SensorID, target, c.Field, string(value), sensorChangeID); err != nil {
			return fmt.Errorf("record %s change on board %d: %w", c.Field, boardID, err)
		}
	}
	return nil
}

// unretireNamed ends the retirement of the sensor an added one is: same name,
// measurement and chip type. A name another sensor of that measurement holds
// brings nothing back.
func unretireNamed(ctx context.Context, q Querier, boardID int64, added *configpb.SensorConfig) error {
	rows, err := q.Query(ctx, `
		SELECT s.sensor_id, st.name, COALESCE(sc.name, ''), s.holds_name,
		       EXISTS (SELECT 1 FROM sensor_retirement_history h
		               WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL)
		FROM sensor s
		JOIN sensor_type st ON st.sensor_type_id = s.sensor_type_id
		LEFT JOIN sensor_chip sc ON sc.sensor_chip_id = s.sensor_chip_id
		WHERE s.board_id = $1 AND s.name = $2
		ORDER BY s.sensor_id
	`, boardID, added.GetName())
	if err != nil {
		return fmt.Errorf("find sensors named %q on board %d: %w", added.GetName(), boardID, err)
	}
	defer rows.Close()

	var returning int64
	held := false
	for rows.Next() {
		var id int64
		var typeName, chipName string
		var holds, retired bool
		if err := rows.Scan(&id, &typeName, &chipName, &holds, &retired); err != nil {
			return fmt.Errorf("scan sensor named %q on board %d: %w", added.GetName(), boardID, err)
		}
		if t := added.GetSensorType(); t != 0 && t != SensorTypeFromName(typeName) {
			continue
		}
		chip := configcompose.ChipTypeFromName(chipName)
		if added.GetChipType() != 0 && chip != 0 && added.GetChipType() != chip {
			continue
		}
		if retired {
			returning = id
		}
		held = held || holds
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("find sensors named %q on board %d: %w", added.GetName(), boardID, err)
	}
	rows.Close()
	if returning == 0 || held {
		return nil
	}
	return Unretire(ctx, q, returning)
}

// OpenChanges returns the board's unrejected owner changes.
func OpenChanges(ctx context.Context, q Querier, boardID int64) ([]configcompose.DesiredChange, error) {
	rows, err := q.Query(ctx, `
		SELECT sensor_desired_change_id, sensor_id, field, value,
		       accepted_at IS NOT NULL, last_sent_version IS NOT NULL
		FROM sensor_desired_change
		WHERE board_id = $1 AND valid_to IS NULL
		ORDER BY sensor_desired_change_id
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list open changes for board %d: %w", boardID, err)
	}
	defer rows.Close()

	var out []configcompose.DesiredChange
	for rows.Next() {
		c := configcompose.DesiredChange{Value: &configpb.SensorConfig{}}
		var field string
		var value []byte
		if err := rows.Scan(&c.ChangeID, &c.SensorID, &field, &value, &c.Accepted, &c.Sent); err != nil {
			return nil, fmt.Errorf("scan open change for board %d: %w", boardID, err)
		}
		c.Field = configcompose.ChangeField(field)
		if err := protojson.Unmarshal(value, c.Value); err != nil {
			return nil, fmt.Errorf("unmarshal change %d: %w", c.ChangeID, err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// HoldStates returns the input to configcompose.Holds for every sensor on the
// board, keyed by sensor_id.
func HoldStates(ctx context.Context, q Querier, boardID int64) (map[int64]configcompose.HoldState, error) {
	// Poll intervals come from the last accepted config, matched by name.
	polls := map[string]time.Duration{}
	var configJSON []byte
	err := q.QueryRow(ctx, `
		SELECT config_json FROM device_config
		WHERE board_id = $1 AND accepted ORDER BY version DESC LIMIT 1
	`, boardID).Scan(&configJSON)
	switch {
	case err == nil:
		var cfg configpb.DeviceConfig
		if err := protojson.Unmarshal(configJSON, &cfg); err != nil {
			return nil, fmt.Errorf("unmarshal config for board %d: %w", boardID, err)
		}
		for _, sc := range cfg.Sensors {
			polls[sc.GetName()] = time.Duration(sc.GetPollIntervalMs()) * time.Millisecond
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("get accepted config for board %d: %w", boardID, err)
	}

	rows, err := q.Query(ctx, `
		WITH last AS (
			SELECT s.sensor_id, s.name,
			       (SELECT MAX(r.recorded_at) FROM sensor_reading r
			        WHERE r.sensor_id = s.sensor_id AND r.valid
			          -- A sensor brought back holds nothing on its old readings.
			          AND r.recorded_at > COALESCE((SELECT MAX(rh.valid_to) FROM sensor_retirement_history rh
			                                        WHERE rh.sensor_id = s.sensor_id), '-infinity')) AS reading_at
			FROM sensor s
			WHERE s.board_id = $1
		)
		SELECT l.sensor_id, l.name, l.reading_at,
		       COALESCE(GREATEST(b.last_seen_at, (SELECT MAX(reading_at) FROM last)), NOW()),
		       EXISTS (SELECT 1 FROM sensor_desired_change c
		               WHERE c.sensor_id = l.sensor_id AND c.valid_to IS NULL AND c.accepted_at IS NULL),
		       EXISTS (SELECT 1 FROM sensor_retirement_history h
		               WHERE h.sensor_id = l.sensor_id AND h.valid_to IS NULL)
		FROM last l
		JOIN board b ON b.board_id = $1
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list hold states for board %d: %w", boardID, err)
	}
	defer rows.Close()

	out := map[int64]configcompose.HoldState{}
	for rows.Next() {
		var id int64
		var name string
		var h configcompose.HoldState
		if err := rows.Scan(&id, &name, &h.LastReadingAt, &h.BoardLastHeardAt, &h.ChangeWaiting, &h.Retired); err != nil {
			return nil, fmt.Errorf("scan hold state for board %d: %w", boardID, err)
		}
		h.PollInterval = polls[name]
		out[id] = h
	}
	return out, rows.Err()
}

// MarkSent records that config version carries the given changes.
func MarkSent(ctx context.Context, q Querier, version int64, changeIDs []int64) error {
	if _, err := q.Exec(ctx, `
		UPDATE sensor_desired_change
		SET first_sent_version = COALESCE(first_sent_version, $1), last_sent_version = $1
		WHERE sensor_desired_change_id = ANY($2)
	`, version, changeIDs); err != nil {
		return fmt.Errorf("mark changes sent in version %d: %w", version, err)
	}
	if _, err := q.Exec(ctx, `
		UPDATE sensor_change
		SET first_sent_version = COALESCE(first_sent_version, $1), last_sent_version = $1
		WHERE sensor_change_id IN (
			SELECT sensor_change_id FROM sensor_desired_change
			WHERE sensor_desired_change_id = ANY($2) AND sensor_change_id IS NOT NULL)
	`, version, changeIDs); err != nil {
		return fmt.Errorf("mark sensor changes sent in version %d: %w", version, err)
	}
	return nil
}

// MarkOpenSent records that config version carries every open change.
func MarkOpenSent(ctx context.Context, q Querier, boardID, version int64) error {
	changes, err := OpenChanges(ctx, q, boardID)
	if err != nil {
		return err
	}
	ids := make([]int64, len(changes))
	for i, c := range changes {
		ids[i] = c.ChangeID
	}
	return MarkSent(ctx, q, version, ids)
}

// SupersededChangeSQL is true of a sensor_change row aliased c that a later
// change replaced: one naming any of its sensors, or, while unanswered, one
// that closed every value it wanted. A rejected change is never superseded.
const SupersededChangeSQL = `(c.accepted IS DISTINCT FROM FALSE AND (
	EXISTS (SELECT 1 FROM sensor_change l,
	               jsonb_array_elements(l.sensors) ls, jsonb_array_elements(c.sensors) cs
	        WHERE l.board_id = c.board_id AND l.sensor_change_id > c.sensor_change_id
	          AND (ls->>'sensor_id' = cs->>'sensor_id'
	               OR (ls->>'name' = cs->>'name' AND ls->>'sensor_type' = cs->>'sensor_type')))
	OR (c.answered_at IS NULL AND NOT EXISTS (
	        SELECT 1 FROM sensor_desired_change d
	        WHERE d.sensor_change_id = c.sensor_change_id AND d.valid_to IS NULL))))`

// MarkAccepted records the board's acceptance of the changes version carried.
// An accepted add is closed: the accepted config carries the sensor from then on.
func MarkAccepted(ctx context.Context, q Querier, boardID, version int64) error {
	if _, err := q.Exec(ctx, `
		WITH answered AS (
			UPDATE sensor_desired_change
			SET accepted_at = NOW(), valid_to = CASE WHEN field = 'add' THEN NOW() END
			WHERE board_id = $1 AND valid_to IS NULL AND accepted_at IS NULL AND first_sent_version <= $2
			RETURNING sensor_change_id
		)
		UPDATE sensor_change SET answered_at = NOW(), accepted = TRUE, answer_reason = ''
		WHERE answered_at IS NULL AND sensor_change_id IN (SELECT sensor_change_id FROM answered)
	`, boardID, version); err != nil {
		return fmt.Errorf("mark changes accepted board=%d version=%d: %w", boardID, version, err)
	}
	return nil
}

// MarkRejected closes the unaccepted changes version carried. A stale_version
// reason rejects nothing.
func MarkRejected(ctx context.Context, q Querier, boardID, version int64, reason string) error {
	if reason == StaleVersion {
		return nil
	}
	if _, err := q.Exec(ctx, `
		WITH answered AS (
			UPDATE sensor_desired_change SET valid_to = NOW(), rejected_at = NOW(), rejection_reason = $3
			WHERE board_id = $1 AND valid_to IS NULL AND accepted_at IS NULL
			  AND first_sent_version <= $2 AND last_sent_version >= $2
			RETURNING sensor_change_id
		)
		UPDATE sensor_change SET answered_at = NOW(), accepted = FALSE, answer_reason = $3
		WHERE answered_at IS NULL AND sensor_change_id IN (SELECT sensor_change_id FROM answered)
	`, boardID, version, reason); err != nil {
		return fmt.Errorf("mark changes rejected board=%d version=%d: %w", boardID, version, err)
	}
	return nil
}

// Retire opens a retirement for each sensor not already retired, releasing its
// name and dropping what the owner was waiting for on it. Run it in a
// transaction.
func Retire(ctx context.Context, q Querier, sensorIDs []int64) error {
	for _, id := range sensorIDs {
		var boardID int64
		var i2c *int32
		var muxJSON []byte
		var typeName string
		if err := q.QueryRow(ctx, `
			UPDATE sensor s SET holds_name = FALSE
			FROM sensor_type st
			WHERE s.sensor_id = $1 AND st.sensor_type_id = s.sensor_type_id
			RETURNING s.board_id, s.i2c_address, s.mux_path, st.name
		`, id).Scan(&boardID, &i2c, &muxJSON, &typeName); err != nil {
			return fmt.Errorf("retire sensor %d: %w", id, err)
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO sensor_retirement_history (sensor_id) VALUES ($1)
			ON CONFLICT (sensor_id) WHERE valid_to IS NULL DO NOTHING
		`, id); err != nil {
			return fmt.Errorf("retire sensor %d: %w", id, err)
		}
		hwTarget := ""
		if i2c != nil {
			sc := &configpb.SensorConfig{
				I2CAddress: uint32(*i2c),
				SensorType: SensorTypeFromName(typeName),
			}
			var hops []struct {
				MuxAddress uint32 `json:"muxAddress"`
				MuxChannel uint32 `json:"muxChannel"`
			}
			if err := json.Unmarshal(muxJSON, &hops); err != nil {
				return fmt.Errorf("unmarshal mux_path for sensor %d: %w", id, err)
			}
			for _, h := range hops {
				sc.MuxPath = append(sc.MuxPath, &configpb.MuxHop{MuxAddress: h.MuxAddress, MuxChannel: h.MuxChannel})
			}
			hwTarget = configcompose.HardwareKey(sc)
		}
		if _, err := q.Exec(ctx, `
			UPDATE sensor_desired_change SET valid_to = NOW()
			WHERE board_id = $1 AND valid_to IS NULL AND (sensor_id = $2 OR target_key = $3)
		`, boardID, id, hwTarget); err != nil {
			return fmt.Errorf("close changes of retired sensor %d: %w", id, err)
		}
	}
	return nil
}

// Unretire closes the sensor's open retirement, if any, and gives it back its
// name unless another sensor holds it.
func Unretire(ctx context.Context, q Querier, sensorID int64) error {
	if _, err := q.Exec(ctx, `
		UPDATE sensor_retirement_history SET valid_to = NOW()
		WHERE sensor_id = $1 AND valid_to IS NULL
	`, sensorID); err != nil {
		return fmt.Errorf("unretire sensor %d: %w", sensorID, err)
	}
	if _, err := q.Exec(ctx, `
		UPDATE sensor s SET holds_name = TRUE
		WHERE s.sensor_id = $1 AND NOT EXISTS (
			SELECT 1 FROM sensor o
			WHERE o.board_id = s.board_id AND o.name = s.name AND o.holds_name AND o.sensor_id <> s.sensor_id
		)
	`, sensorID); err != nil {
		return fmt.Errorf("restore name of sensor %d: %w", sensorID, err)
	}
	return nil
}

// RetiredSensorIDs returns the board's retired sensors.
func RetiredSensorIDs(ctx context.Context, q Querier, boardID int64) (map[int64]bool, error) {
	rows, err := q.Query(ctx, `
		SELECT h.sensor_id FROM sensor_retirement_history h
		JOIN sensor s ON s.sensor_id = h.sensor_id
		WHERE s.board_id = $1 AND h.valid_to IS NULL
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list retired sensors for board %d: %w", boardID, err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("scan retired sensors for board %d: %w", boardID, err)
	}
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// SensorTypeFromName maps a sensor_type.name to its SensorType.
func SensorTypeFromName(name string) firmwarepb.SensorType {
	return firmwarepb.SensorType(firmwarepb.SensorType_value["SENSOR_TYPE_"+strings.ToUpper(name)])
}
