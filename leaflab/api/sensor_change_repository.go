package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/leaflab/sensorchange"
)

// errSensorChangeStoreUnimplemented is returned by the store methods that have
// no body yet.
var errSensorChangeStoreUnimplemented = errors.New("sensor change store not implemented")

// sensorChangeWrite is everything one add or rewire stores atomically.
type sensorChangeWrite struct {
	Submission      sensorchange.Submission
	ConfigJSON      []byte
	Changes         []configcompose.DesiredChange
	RetireSensorIDs []int64
	// SupersedeChangeIDs are open changes these replace under another target key.
	SupersedeChangeIDs []int64
	// ChipName is Submission.ChipType's sensor_chip.name.
	ChipName string
}

// chipTypeRow is one addable chip from the catalog tables.
type chipTypeRow struct {
	Name         string
	Description  string
	Measurements []chipMeasurementRow
	Addresses    []chipAddressRow
}

type chipMeasurementRow struct {
	TypeName string
	Unit     string
}

type chipAddressRow struct {
	I2CAddress uint32
	IsDefault  bool
	AddrConfig string
}

// sensorChangeStore is the storage behind the sensor change RPCs.
type sensorChangeStore interface {
	// SubmitSensorChange records the change, its config version, wanted values
	// and retirements in one transaction.
	SubmitSensorChange(ctx context.Context, in sensorChangeWrite) (changeID, version int64, err error)
	// GetSensorChange returns found=false for an unknown id.
	GetSensorChange(ctx context.Context, changeID int64) (sensorchange.Record, bool, error)
	// ListSensorChanges returns the board's changes, newest first.
	ListSensorChanges(ctx context.Context, boardID int64) ([]sensorchange.Record, error)
	// ListSensorWiringHistory returns the sensor's wiring periods, newest first.
	ListSensorWiringHistory(ctx context.Context, sensorID int64) ([]sensorchange.WiringPeriod, error)
	ListChipTypes(ctx context.Context) ([]chipTypeRow, error)
}

func (r *Repository) SubmitSensorChange(ctx context.Context, in sensorChangeWrite) (int64, int64, error) {
	sub := in.Submission
	hops := make([]muxHopJSON, 0, len(sub.MuxPath))
	for _, h := range sub.MuxPath {
		hops = append(hops, muxHopJSON{MuxAddress: h.GetMuxAddress(), MuxChannel: h.GetMuxChannel()})
	}
	muxJSON, err := json.Marshal(hops)
	if err != nil {
		return 0, 0, fmt.Errorf("marshal mux_path: %w", err)
	}
	sensorsJSON, err := json.Marshal(sub.Sensors)
	if err != nil {
		return 0, 0, fmt.Errorf("marshal sensors: %w", err)
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("begin sensor change tx for board %d: %w", sub.BoardID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	version, err := desiredstate.InsertConfig(ctx, tx, sub.BoardID, in.ConfigJSON, 0)
	if err != nil {
		return 0, 0, err
	}
	// Retiring first: it closes changes aimed at the retired sensor's position.
	if err := desiredstate.Retire(ctx, tx, in.RetireSensorIDs); err != nil {
		return 0, 0, err
	}
	if err := desiredstate.Supersede(ctx, tx, sub.BoardID, in.SupersedeChangeIDs); err != nil {
		return 0, 0, err
	}
	var changeID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO sensor_change (board_id, kind, chip_type, i2c_address, mux_path, sensors,
		                           submitted_by_user_id, submitted_by_credential_id)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7, $8)
		RETURNING sensor_change_id
	`, sub.BoardID, string(sub.Kind), in.ChipName, int32(sub.I2CAddress), string(muxJSON), string(sensorsJSON),
		sub.SubmittedByUserID, sub.CredentialID).Scan(&changeID); err != nil {
		return 0, 0, fmt.Errorf("insert sensor_change for board %d: %w", sub.BoardID, err)
	}
	if err := desiredstate.RecordSubmittedChanges(ctx, tx, sub.BoardID, changeID, in.Changes); err != nil {
		return 0, 0, err
	}
	if err := desiredstate.MarkOpenSent(ctx, tx, sub.BoardID, version); err != nil {
		return 0, 0, err
	}
	// An owner change re-arms automatic convergence for the sensors it names.
	var sensorIDs []int64
	for _, s := range sub.Sensors {
		if s.SensorID != nil {
			sensorIDs = append(sensorIDs, *s.SensorID)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE sensor
		SET corrective_push_attempts = 0, corrective_push_outstanding_version = NULL
		WHERE sensor_id = ANY($1)
	`, sensorIDs); err != nil {
		return 0, 0, fmt.Errorf("reset corrective push state for board %d: %w", sub.BoardID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, 0, fmt.Errorf("commit sensor change tx for board %d: %w", sub.BoardID, err)
	}
	return changeID, version, nil
}

func (r *Repository) GetSensorChange(context.Context, int64) (sensorchange.Record, bool, error) {
	return sensorchange.Record{}, false, errSensorChangeStoreUnimplemented
}

func (r *Repository) ListSensorChanges(context.Context, int64) ([]sensorchange.Record, error) {
	return nil, errSensorChangeStoreUnimplemented
}

// ListSensorWiringHistory returns the sensor's wiring periods, newest first.
func (r *Repository) ListSensorWiringHistory(ctx context.Context, sensorID int64) ([]sensorchange.WiringPeriod, error) {
	rows, err := r.db.Query(ctx, `
		SELECT i2c_address, mux_path, valid_from, valid_to
		FROM sensor_hw_history
		WHERE sensor_id = $1
		ORDER BY valid_from DESC, valid_to DESC NULLS FIRST
	`, sensorID)
	if err != nil {
		return nil, fmt.Errorf("list wiring history of sensor %d: %w", sensorID, err)
	}
	defer rows.Close()

	var out []sensorchange.WiringPeriod
	for rows.Next() {
		var p sensorchange.WiringPeriod
		var address *int32
		var muxJSON []byte
		if err := rows.Scan(&address, &muxJSON, &p.ValidFrom, &p.ValidTo); err != nil {
			return nil, fmt.Errorf("scan wiring period of sensor %d: %w", sensorID, err)
		}
		if address != nil {
			a := uint32(*address)
			p.I2CAddress = &a
		}
		if p.MuxPath, err = parseMuxPath(muxJSON); err != nil {
			return nil, fmt.Errorf("wiring period of sensor %d: %w", sensorID, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list wiring history of sensor %d: %w", sensorID, err)
	}
	return out, nil
}

// ListChipTypes returns the catalog chips that have measurements, by name.
func (r *Repository) ListChipTypes(ctx context.Context) ([]chipTypeRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT c.sensor_chip_id, c.name, COALESCE(c.description, ''), st.name, st.default_unit
		FROM sensor_chip c
		JOIN sensor_chip_type ct ON ct.sensor_chip_id = c.sensor_chip_id
		JOIN sensor_type st ON st.sensor_type_id = ct.sensor_type_id
		ORDER BY c.name, st.name
	`)
	if err != nil {
		return nil, fmt.Errorf("list chip types: %w", err)
	}
	defer rows.Close()

	var out []chipTypeRow
	var ids []int64
	for rows.Next() {
		var id int64
		var name, description string
		var m chipMeasurementRow
		if err := rows.Scan(&id, &name, &description, &m.TypeName, &m.Unit); err != nil {
			return nil, fmt.Errorf("scan chip type: %w", err)
		}
		if len(ids) == 0 || ids[len(ids)-1] != id {
			ids = append(ids, id)
			out = append(out, chipTypeRow{Name: name, Description: description})
		}
		out[len(out)-1].Measurements = append(out[len(out)-1].Measurements, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list chip types: %w", err)
	}

	addrRows, err := r.db.Query(ctx, `
		SELECT sensor_chip_id, i2c_address, is_default, COALESCE(addr_config, '')
		FROM sensor_chip_address
		ORDER BY sensor_chip_id, i2c_address
	`)
	if err != nil {
		return nil, fmt.Errorf("list chip addresses: %w", err)
	}
	defer addrRows.Close()
	for addrRows.Next() {
		var id int64
		var address int32
		var a chipAddressRow
		if err := addrRows.Scan(&id, &address, &a.IsDefault, &a.AddrConfig); err != nil {
			return nil, fmt.Errorf("scan chip address: %w", err)
		}
		a.I2CAddress = uint32(address)
		if i := slices.Index(ids, id); i >= 0 {
			out[i].Addresses = append(out[i].Addresses, a)
		}
	}
	return out, addrRows.Err()
}
