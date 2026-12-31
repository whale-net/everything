package sensoringest

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"google.golang.org/protobuf/encoding/protojson"
)

// SensorUpsert is the outcome for one reported sensor.
type SensorUpsert struct {
	SensorID int64
	// Name is the name the sensor is stored under, which is not the reported one
	// while a rename waits on the board.
	Name string
	Err  error
}

// PositionKey identifies a hardware position; "" when hw carries no address.
func PositionKey(hw *HardwareAddress) string {
	if hw == nil || hw.I2CAddress == 0 {
		return ""
	}
	return fmt.Sprintf("%d%v", hw.I2CAddress, hw.MuxHops())
}

// UpsertSensors writes the sensors of one board report and returns one result
// per entry, in order. resolveSensors decides which stored sensor each one is;
// that sensor takes the reported name and wiring, keeping its sensor_id and so
// its history. A report of the name a waiting rename replaces leaves the new
// name in place. A sensor displaced from a name or position gives it up in the
// same transaction and keeps both for its own history. One entry failing does not
// stop the others.
//
// The board's sensors left out of reported are recorded as missing from it.
//
// A retired sensor that is reported stays retired until the board has accepted
// a config sent since its retirement.
func UpsertSensors(ctx context.Context, db *pgxpool.Pool, boardID int64, reported []ReportedSensor) ([]SensorUpsert, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin sensor upsert tx for board %d: %w", boardID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	// Serialized against config pushes, which record owner changes.
	if err := desiredstate.LockBoardVersions(ctx, tx, boardID); err != nil {
		return nil, err
	}
	stored, err := loadStoredSensors(ctx, tx, boardID)
	if err != nil {
		return nil, err
	}
	ids := resolveSensors(reported, stored)
	byID := map[int64]storedSensor{}
	for _, s := range stored {
		byID[s.ID] = s
	}
	// Names the report gives a sensor, not counting ones a rename is replacing.
	claimedNames := map[string]bool{}
	for i, d := range reported {
		if s := byID[ids[i]]; !s.awaitsRenameFrom(d.Name) {
			claimedNames[d.Name] = true
		}
	}

	out := make([]SensorUpsert, len(reported))
	// Non-nil when empty, so that a report of nothing marks every sensor.
	present := make([]int64, 0, len(reported))
	for i, d := range reported {
		s := byID[ids[i]]
		// A new name the board reports on another sensor is that sensor's.
		if s.awaitsRenameFrom(d.Name) && !claimedNames[s.Name] {
			d.Name = s.Name
		}
		// A nested Begin is a savepoint.
		sp, err := tx.Begin(ctx)
		if err != nil {
			return nil, fmt.Errorf("savepoint for sensor %q: %w", d.Name, err)
		}
		id, err := writeSensor(ctx, sp, boardID, ids[i], s.Retired, d)
		if err != nil {
			out[i].Err = fmt.Errorf("upsert sensor %q on board %d: %w", d.Name, boardID, err)
			if err := sp.Rollback(ctx); err != nil {
				return nil, fmt.Errorf("roll back sensor %q: %w", d.Name, err)
			}
			if ids[i] != 0 {
				present = append(present, ids[i])
			}
			continue
		}
		if err := sp.Commit(ctx); err != nil {
			return nil, fmt.Errorf("release sensor %q: %w", d.Name, err)
		}
		out[i].SensorID, out[i].Name = id, d.Name
		present = append(present, id)
	}

	if err := recordReportPresence(ctx, tx, boardID, present); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit sensor upsert tx for board %d: %w", boardID, err)
	}
	return out, nil
}

// recordReportPresence ends the absence of each sensor in present and opens one
// for every other sensor of the board that has none open.
func recordReportPresence(ctx context.Context, tx pgx.Tx, boardID int64, present []int64) error {
	if _, err := tx.Exec(ctx, `
		UPDATE sensor_report_absence_history SET valid_to = NOW()
		WHERE valid_to IS NULL AND sensor_id = ANY($1)
	`, present); err != nil {
		return fmt.Errorf("end report absences on board %d: %w", boardID, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO sensor_report_absence_history (sensor_id)
		SELECT s.sensor_id FROM sensor s
		WHERE s.board_id = $1 AND NOT (s.sensor_id = ANY($2))
		  AND NOT EXISTS (SELECT 1 FROM sensor_report_absence_history h
		                  WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL)
	`, boardID, present); err != nil {
		return fmt.Errorf("record report absences on board %d: %w", boardID, err)
	}
	return nil
}

// writeSensor applies d to sensorID, or inserts it when sensorID is 0.
func writeSensor(ctx context.Context, tx pgx.Tx, boardID, sensorID int64, retired bool, d ReportedSensor) (int64, error) {
	holds := true
	if retired {
		tag, err := tx.Exec(ctx, `
			UPDATE sensor_retirement_history h SET valid_to = NOW()
			WHERE h.sensor_id = $1 AND h.valid_to IS NULL
			  AND EXISTS (SELECT 1 FROM device_config dc
			              WHERE dc.board_id = $2 AND dc.accepted AND dc.pushed_at > h.valid_from)
		`, sensorID, boardID)
		if err != nil {
			return 0, fmt.Errorf("end retirement: %w", err)
		}
		holds = tag.RowsAffected() > 0
	}

	var i2cAddr *uint32
	muxJSON := []byte(`[]`)
	if d.HW != nil && d.HW.I2CAddress > 0 {
		i2cAddr = &d.HW.I2CAddress
		var err error
		if muxJSON, err = json.Marshal(d.HW.MuxHops()); err != nil {
			return 0, fmt.Errorf("marshal mux_path: %w", err)
		}
	}

	// Whoever else holds the name, or claims the position for the same
	// measurement, gives it up. One also in this report takes it back with its
	// own write.
	if _, err := tx.Exec(ctx, `
		UPDATE sensor SET holds_name = FALSE
		WHERE board_id = $1 AND holds_name AND sensor_id <> $3
		  AND (name = $2
		       OR (i2c_address = $4::int AND sensor_type_id = $5 AND mux_path = $6::jsonb))
	`, boardID, d.Name, sensorID, i2cAddr, d.SensorTypeID, muxJSON); err != nil {
		return 0, fmt.Errorf("release name and position: %w", err)
	}

	if sensorID == 0 {
		err := tx.QueryRow(ctx, `
			INSERT INTO sensor (board_id, sensor_type_id, name, unit, i2c_address, mux_path, registered_at)
			VALUES ($1, $2, $3, $4, $5, $6::jsonb, NOW())
			RETURNING sensor_id
		`, boardID, d.SensorTypeID, d.Name, d.Unit, i2cAddr, muxJSON).Scan(&sensorID)
		return sensorID, err
	}

	_, err := tx.Exec(ctx, `
		UPDATE sensor
		SET name = $2, unit = $3, holds_name = $4,
		    i2c_address = COALESCE($5, i2c_address),
		    mux_path = CASE WHEN $5::int IS NULL THEN mux_path ELSE $6::jsonb END
		WHERE sensor_id = $1
	`, sensorID, d.Name, d.Unit, holds, i2cAddr, muxJSON)
	return sensorID, err
}

// loadStoredSensors returns what resolveSensors needs of the board's sensors.
func loadStoredSensors(ctx context.Context, tx pgx.Tx, boardID int64) ([]storedSensor, error) {
	rows, err := tx.Query(ctx, `
		SELECT s.sensor_id, s.sensor_type_id, s.name, COALESCE(sc.name, ''),
		       COALESCE(s.i2c_address, 0), s.mux_path, s.holds_name,
		       EXISTS (SELECT 1 FROM sensor_retirement_history h
		               WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL),
		       ARRAY(SELECT n.name FROM sensor_name_history n
		             WHERE n.sensor_id = s.sensor_id AND n.valid_to IS NOT NULL)
		FROM sensor s
		LEFT JOIN sensor_chip sc ON sc.sensor_chip_id = s.sensor_chip_id
		WHERE s.board_id = $1
		ORDER BY s.sensor_id
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list sensors of board %d: %w", boardID, err)
	}
	defer rows.Close()

	var out []storedSensor
	index := map[int64]int{}
	for rows.Next() {
		var s storedSensor
		var hw HardwareAddress
		var i2c int32
		var muxJSON []byte
		var former []string
		if err := rows.Scan(&s.ID, &s.SensorTypeID, &s.Name, &s.ChipModel,
			&i2c, &muxJSON, &s.HoldsName, &s.Retired, &former); err != nil {
			return nil, fmt.Errorf("scan sensor of board %d: %w", boardID, err)
		}
		if err := json.Unmarshal(muxJSON, &hw.MuxPath); err != nil {
			return nil, fmt.Errorf("unmarshal mux_path for sensor %d: %w", s.ID, err)
		}
		hw.I2CAddress = uint32(i2c)
		s.Position = PositionKey(&hw)
		s.FormerNames = map[string]bool{}
		for _, n := range former {
			s.FormerNames[n] = true
		}
		index[s.ID] = len(out)
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list sensors of board %d: %w", boardID, err)
	}
	rows.Close()

	changes, err := tx.Query(ctx, `
		SELECT sensor_desired_change_id, sensor_id, field, value, accepted_at IS NULL
		FROM sensor_desired_change
		WHERE board_id = $1 AND valid_to IS NULL AND sensor_id IS NOT NULL
		  AND field IN ('name', 'wiring')
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list open changes of board %d: %w", boardID, err)
	}
	defer changes.Close()
	for changes.Next() {
		var changeID, sensorID int64
		var field string
		var value []byte
		var waiting bool
		if err := changes.Scan(&changeID, &sensorID, &field, &value, &waiting); err != nil {
			return nil, fmt.Errorf("scan open change of board %d: %w", boardID, err)
		}
		var sc configpb.SensorConfig
		if err := protojson.Unmarshal(value, &sc); err != nil {
			return nil, fmt.Errorf("unmarshal change %d: %w", changeID, err)
		}
		i, ok := index[sensorID]
		if !ok {
			continue
		}
		switch {
		case field == "name":
			out[i].RenameTo, out[i].RenameID, out[i].RenameWaiting = sc.GetName(), changeID, waiting
		case waiting:
			hw := &HardwareAddress{I2CAddress: sc.GetI2CAddress()}
			for _, h := range sc.GetMuxPath() {
				hw.MuxPath = append(hw.MuxPath, MuxHop{MuxAddress: h.GetMuxAddress(), MuxChannel: h.GetMuxChannel()})
			}
			out[i].WantedPosition = PositionKey(hw)
		}
	}
	return out, changes.Err()
}
