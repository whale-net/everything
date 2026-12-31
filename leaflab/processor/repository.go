package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	firmwarepb "github.com/whale-net/everything/firmware/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"google.golang.org/protobuf/encoding/protojson"
)

// Repository holds all DB write operations for the processor.
type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// UpsertBoard inserts a board row if it doesn't exist, or updates last_seen_at
// if it does. Returns the board_id.
func (r *Repository) UpsertBoard(ctx context.Context, deviceID string) (int64, error) {
	var boardID int64
	err := r.db.QueryRow(ctx, `
		INSERT INTO board (device_id, registered_at, last_seen_at)
		VALUES ($1, NOW(), NOW())
		ON CONFLICT (device_id) DO UPDATE
			SET last_seen_at = NOW()
		RETURNING board_id
	`, deviceID).Scan(&boardID)
	if err != nil {
		return 0, fmt.Errorf("upsert board %q: %w", deviceID, err)
	}
	return boardID, nil
}

// UpsertSensorType inserts a sensor_type by name if it doesn't exist.
func (r *Repository) UpsertSensorType(ctx context.Context, name, unit string) (int64, error) {
	var id int64
	err := r.db.QueryRow(ctx, `
		INSERT INTO sensor_type (name, default_unit)
		VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE
			SET default_unit = sensor_type.default_unit
		RETURNING sensor_type_id
	`, name, unit).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("upsert sensor_type %q: %w", name, err)
	}
	return id, nil
}

// MuxHop is one step in a cascaded I2C mux chain, ordered outer→inner.
type MuxHop struct {
	MuxAddress uint32 `json:"muxAddress"`
	MuxChannel uint32 `json:"muxChannel"`
}

// HardwareAddress identifies a sensor by its physical wiring.
// MuxPath is empty when the sensor is directly on the root I2C bus.
type HardwareAddress struct {
	I2CAddress uint32
	MuxPath    []MuxHop // ordered outer→inner; nil/empty = no mux
}

// muxHops returns the mux path as a non-nil slice (safe for json.Marshal).
func (h *HardwareAddress) muxHops() []MuxHop {
	if h == nil || len(h.MuxPath) == 0 {
		return []MuxHop{}
	}
	return h.MuxPath
}

// UpsertSensorLabel records a name in sensor_name_history.
// If the current open label already has this name, it is a no-op.
// Otherwise it closes the open label and opens a new one.
func (r *Repository) UpsertSensorLabel(ctx context.Context, sensorID int64, name string) error {
	var currentName string
	err := r.db.QueryRow(ctx, `
		SELECT name FROM sensor_name_history WHERE sensor_id = $1 AND valid_to IS NULL
	`, sensorID).Scan(&currentName)

	if err == nil && currentName == name {
		return nil // unchanged
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("get current label for sensor %d: %w", sensorID, err)
	}

	// Close current open label if one exists.
	if err == nil {
		if _, err := r.db.Exec(ctx, `
			UPDATE sensor_name_history SET valid_to = NOW() WHERE sensor_id = $1 AND valid_to IS NULL
		`, sensorID); err != nil {
			return fmt.Errorf("close label for sensor %d: %w", sensorID, err)
		}
	}

	if _, err := r.db.Exec(ctx, `
		INSERT INTO sensor_name_history (sensor_id, name) VALUES ($1, $2)
	`, sensorID, name); err != nil {
		return fmt.Errorf("insert label for sensor %d: %w", sensorID, err)
	}
	return nil
}

// reportableSensor matches the rows a board's readings can belong to: the
// holder of a name, or a retired sensor the board still reports under it.
const reportableSensor = `(s.holds_name OR EXISTS (SELECT 1 FROM sensor_retirement_history h
		WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL))`

// readingSensors resolves each (device, published name) to the sensor whose
// readings arrive under it, keyed as wireName keys it. A board that has not
// applied a rename still publishes the earlier name, so that beats a sensor
// only waiting to take the name. A sensor holding its name beats a retired one.
const readingSensors = `
	WITH named AS (
		SELECT s.sensor_id, s.board_id, s.name, s.holds_name,
		       EXISTS (SELECT 1 FROM sensor_desired_change c
		               WHERE c.sensor_id = s.sensor_id AND c.field = 'name'
		                 AND c.valid_to IS NULL AND c.accepted_at IS NULL) AS rename_waiting
		FROM sensor s
		WHERE ` + reportableSensor + `
	), candidate AS (
		SELECT sensor_id, board_id, name, holds_name,
		       CASE WHEN rename_waiting THEN 0 ELSE 2 END AS rank,
		       NULL::timestamptz AS left_at
		FROM named
		UNION ALL
		SELECT s.sensor_id, s.board_id, n.name, s.holds_name, 1, n.valid_to
		FROM named s
		JOIN sensor_name_history n ON n.sensor_id = s.sensor_id AND n.valid_to IS NOT NULL
		WHERE s.holds_name AND s.rename_waiting
	)
	SELECT DISTINCT ON (b.device_id, replace(c.name, '/', '.'))
	       b.device_id, replace(c.name, '/', '.'), c.sensor_id, c.board_id
	FROM candidate c
	JOIN board b ON b.board_id = c.board_id
	WHERE ($1 = '' OR b.device_id = $1) AND ($2 = '' OR replace(c.name, '/', '.') = $2)
	ORDER BY b.device_id, replace(c.name, '/', '.'),
	         c.holds_name DESC, c.rank DESC, c.left_at DESC, c.sensor_id DESC
`

// GetSensor returns the SensorInfo for a specific device+sensor name, or
// (zero, false) if not found. Used for cache-miss recovery. Region is not
// part of the result: readings resolve it from the sensor row at insert
// time (see InsertReading).
func (r *Repository) GetSensor(ctx context.Context, deviceID, sensorName string) (SensorInfo, bool, error) {
	if deviceID == "" || sensorName == "" {
		return SensorInfo{}, false, nil
	}
	var info SensorInfo
	var device, name string
	err := r.db.QueryRow(ctx, readingSensors, deviceID, wireName(sensorName)).
		Scan(&device, &name, &info.SensorID, &info.BoardID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SensorInfo{}, false, nil
		}
		return SensorInfo{}, false, fmt.Errorf("get sensor %q/%q: %w", deviceID, sensorName, err)
	}
	return info, true, nil
}

// LoadSensorCache queries all boards and their sensors from the DB and
// returns them as a map of device_id → sensor_name → SensorInfo.
func (r *Repository) LoadSensorCache(ctx context.Context) (map[string]map[string]SensorInfo, error) {
	rows, err := r.db.Query(ctx, readingSensors, "", "")
	if err != nil {
		return nil, fmt.Errorf("load sensor cache: %w", err)
	}
	defer rows.Close()

	out := make(map[string]map[string]SensorInfo)
	for rows.Next() {
		var deviceID, sensorName string
		var info SensorInfo
		if err := rows.Scan(&deviceID, &sensorName, &info.SensorID, &info.BoardID); err != nil {
			return nil, fmt.Errorf("scan sensor row: %w", err)
		}
		if out[deviceID] == nil {
			out[deviceID] = make(map[string]SensorInfo)
		}
		out[deviceID][sensorName] = info
	}
	return out, rows.Err()
}

// LoadConfigVersionCache returns the latest accepted config version per device.
func (r *Repository) LoadConfigVersionCache(ctx context.Context) (map[string]int64, error) {
	rows, err := r.db.Query(ctx, `
		SELECT b.device_id, MAX(dc.version)
		FROM device_config dc
		JOIN board b ON b.board_id = dc.board_id
		WHERE dc.accepted = TRUE
		GROUP BY b.device_id
	`)
	if err != nil {
		return nil, fmt.Errorf("load config version cache: %w", err)
	}
	defer rows.Close()

	out := make(map[string]int64)
	for rows.Next() {
		var deviceID string
		var version int64
		if err := rows.Scan(&deviceID, &version); err != nil {
			return nil, fmt.Errorf("scan config version row: %w", err)
		}
		out[deviceID] = version
	}
	return out, rows.Err()
}

// UpsertSensorHWHistory records the sensor's wiring (I2C address and mux path),
// closing the open period and opening the next in one transaction when either
// changed. A report without an address says nothing about the wiring.
func (r *Repository) UpsertSensorHWHistory(ctx context.Context, sensorID int64, hw *HardwareAddress) error {
	if hw == nil || hw.I2CAddress == 0 {
		return nil
	}
	muxJSON, err := json.Marshal(hw.muxHops())
	if err != nil {
		return fmt.Errorf("marshal mux_path for hw history: %w", err)
	}
	address := int32(hw.I2CAddress)

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin hw history tx for sensor %d: %w", sensorID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	// Serializes concurrent reports of one sensor.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM sensor WHERE sensor_id = $1 FOR NO KEY UPDATE`, sensorID); err != nil {
		return fmt.Errorf("lock sensor %d for hw history: %w", sensorID, err)
	}

	var openAddress *int32
	var sameMux bool
	err = tx.QueryRow(ctx, `
		SELECT i2c_address, mux_path = $2::jsonb
		FROM sensor_hw_history
		WHERE sensor_id = $1 AND valid_to IS NULL
	`, sensorID, muxJSON).Scan(&openAddress, &sameMux)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("check hw history for sensor %d: %w", sensorID, err)
	case sameMux && openAddress != nil && *openAddress == address:
		return nil
	}

	if sameMux && openAddress == nil {
		// The open period lacks an address: fill it in, the wiring did not change.
		if _, err := tx.Exec(ctx, `
			UPDATE sensor_hw_history SET i2c_address = $2
			WHERE sensor_id = $1 AND valid_to IS NULL
		`, sensorID, address); err != nil {
			return fmt.Errorf("fill hw history address for sensor %d: %w", sensorID, err)
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE sensor_hw_history SET valid_to = NOW()
			WHERE sensor_id = $1 AND valid_to IS NULL
		`, sensorID); err != nil {
			return fmt.Errorf("close hw history for sensor %d: %w", sensorID, err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO sensor_hw_history (sensor_id, i2c_address, mux_path) VALUES ($1, $2, $3::jsonb)
		`, sensorID, address, muxJSON); err != nil {
			return fmt.Errorf("insert hw history for sensor %d: %w", sensorID, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit hw history tx for sensor %d: %w", sensorID, err)
	}
	return nil
}

// UpsertDeviceConfig records a DeviceConfig push.
func (r *Repository) UpsertDeviceConfig(ctx context.Context, boardID, version int64, configJSON []byte) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO device_config (board_id, version, config_json)
		VALUES ($1, $2, $3)
		ON CONFLICT (board_id, version) DO NOTHING
	`, boardID, version, configJSON)
	if err != nil {
		return fmt.Errorf("upsert device_config board=%d version=%d: %w", boardID, version, err)
	}
	return nil
}

// AckDeviceConfig records the device's ack for a config push and, per NFR4,
// clears corrective_push_outstanding_version for whichever sensor(s) on
// this board had this exact version outstanding as a corrective push (an
// ordinary FR8 user-initiated push never sets that column, so this is a
// no-op in that case). Cleared on both accept and reject -- either way this
// version is no longer awaiting an ack, so it is no longer "outstanding" by
// GetCorrectivePushState's own definition; corrective_push_attempts is left
// untouched (NFR4's sequential/reconnect-storm guard survives an ack either
// way -- see GetCorrectivePushState's doc comment for why that is what
// makes the storm case reachable).
func (r *Repository) AckDeviceConfig(ctx context.Context, boardID, version int64, accepted bool, reason string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin ack device_config tx board=%d version=%d: %w", boardID, version, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	// A re-sent version can be answered twice; an acceptance is never undone.
	tag, err := tx.Exec(ctx, `
		UPDATE device_config
		SET accepted = accepted OR $3, acked_at = NOW(),
		    rejection_reason = CASE WHEN accepted OR $3 THEN '' ELSE $4 END
		WHERE board_id = $1 AND version = $2
	`, boardID, version, accepted, reason)
	if err != nil {
		return fmt.Errorf("ack device_config board=%d version=%d: %w", boardID, version, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("ack device_config board=%d version=%d: %w", boardID, version, errUnknownConfigVersion)
	}

	mark := func() error { return desiredstate.MarkRejected(ctx, tx, boardID, version, reason) }
	if accepted {
		mark = func() error { return desiredstate.MarkAccepted(ctx, tx, boardID, version) }
	}
	if err := mark(); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE sensor
		SET corrective_push_outstanding_version = NULL
		WHERE board_id = $1 AND corrective_push_outstanding_version = $2
	`, boardID, version); err != nil {
		return fmt.Errorf("clear corrective push outstanding marker board=%d version=%d: %w", boardID, version, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit ack device_config tx board=%d version=%d: %w", boardID, version, err)
	}
	return nil
}

// IsKnownChipAddress returns true if i2cAddress is a registered address for the
// named chip. Returns (true, nil) when chip is unknown to the catalog.
func (r *Repository) IsKnownChipAddress(ctx context.Context, chipModel string, i2cAddress uint32) (bool, error) {
	if chipModel == "" {
		return true, nil
	}
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM sensor_chip_address sca
			JOIN sensor_chip sc ON sc.sensor_chip_id = sca.sensor_chip_id
			WHERE sc.name = $1 AND sca.i2c_address = $2
		)
	`, chipModel, int16(i2cAddress)).Scan(&exists)
	if err != nil {
		return true, fmt.Errorf("check chip address for %q 0x%02x: %w", chipModel, i2cAddress, err)
	}
	return exists, nil
}

// SetSensorChipID looks up a sensor_chip by name and sets sensor.sensor_chip_id.
// No-op if chip name is empty or not found in catalog.
func (r *Repository) SetSensorChipID(ctx context.Context, sensorID int64, chipModel string) error {
	if chipModel == "" {
		return nil
	}
	_, err := r.db.Exec(ctx, `
		UPDATE sensor
		SET sensor_chip_id = (SELECT sensor_chip_id FROM sensor_chip WHERE name = $2)
		WHERE sensor_id = $1
		  AND (sensor_chip_id IS NULL OR sensor_chip_id != (SELECT sensor_chip_id FROM sensor_chip WHERE name = $2))
	`, sensorID, chipModel)
	if err != nil {
		return fmt.Errorf("set sensor_chip_id for sensor %d chip %q: %w", sensorID, chipModel, err)
	}
	return nil
}

// InsertReading writes a sensor_reading row.
// configVersion is nil when no config has been accepted for this device yet.
//
// FR8/FR9: the reading's region_id is resolved from sensor.region_id inside
// this same INSERT ... SELECT -- the sensor row's *current* placement in
// Postgres -- rather than from a manifest-time cache entry, so a
// leaflab-api PlaceSensor move attributes every subsequent reading to the
// new region immediately, with no board reboot or config ack in between.
// Readings written before the move keep the region they were stamped with
// (snapshot at insert). The lookup rides the sensor's primary key, so it
// adds no extra round trip to the write.
func (r *Repository) InsertReading(ctx context.Context, sensorID int64, value float64, valid bool, uptimeS uint32, recordedAt time.Time, configVersion *int64) error {
	tag, err := r.db.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, region_id, value, valid, uptime_s, recorded_at, config_version)
		SELECT $1, s.region_id, $2, $3, $4, $5, $6
		FROM sensor s
		WHERE s.sensor_id = $1
	`, sensorID, value, valid, uptimeS, recordedAt, configVersion)
	if err != nil {
		return fmt.Errorf("insert reading for sensor %d: %w", sensorID, err)
	}
	// The SELECT matched no sensor row, so nothing was inserted. Sensors are
	// never deleted (ON DELETE RESTRICT everywhere, no delete path), so this
	// means the cached sensor_id referred to a row that does not exist --
	// fail loudly rather than silently dropping the reading.
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("insert reading for sensor %d: sensor row not found (stale cache entry?)", sensorID)
	}
	return nil
}

// -- FR9/NFR4: process-internal corrective push convergence --------------------

// ListSensorInventoryForBoard returns boardID's current sensor inventory --
// one of leaflab/configcompose.ComposeDesiredSensors' three inputs. Mirrors
// leaflab/api/repository.go's own ListSensorInventoryForBoard exactly (same
// query shape, same excluded no-i2c_address sensors) so FR9's corrective
// push composes from the same data FR8's caller-invoked push does.
//
// Scaffold note: this is a working query, not a stub -- it is plain data
// access, not the convergence *decision* logic (drift detection, NFR4's
// guards) that leaflab/processor/convergence.go's Implementation-phase work
// still owns.
func (r *Repository) ListSensorInventoryForBoard(ctx context.Context, boardID int64) ([]configcompose.InventorySensor, error) {
	rows, err := r.db.Query(ctx, `
		SELECT
			s.sensor_id,
			COALESCE(snh.name, s.name),
			s.unit,
			st.name,
			s.mux_path,
			s.i2c_address,
			s.region_id,
			COALESCE(sc.name, ''),
			EXISTS (SELECT 1 FROM sensor_retirement_history h
			        WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL)
		FROM sensor s
		JOIN sensor_type st ON st.sensor_type_id = s.sensor_type_id
		LEFT JOIN sensor_chip sc ON sc.sensor_chip_id = s.sensor_chip_id
		LEFT JOIN sensor_name_history snh
		       ON snh.sensor_id = s.sensor_id
		      AND snh.valid_to IS NULL
		WHERE s.board_id = $1
		  AND s.i2c_address IS NOT NULL
		  -- A sensor displaced from its name is history, not something to send.
		  AND (s.holds_name OR EXISTS (SELECT 1 FROM sensor_retirement_history h
		                               WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL))
		ORDER BY s.sensor_id
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list sensor inventory for board %d: %w", boardID, err)
	}
	defer rows.Close()

	var inventory []configcompose.InventorySensor
	for rows.Next() {
		var (
			inv            configcompose.InventorySensor
			unit           string
			sensorTypeName string
			muxPathJSON    []byte
			i2cAddress     int32
			chipName       string
		)
		if err := rows.Scan(
			&inv.SensorID,
			&inv.Name,
			&unit,
			&sensorTypeName,
			&muxPathJSON,
			&i2cAddress,
			&inv.RegionID,
			&chipName,
			&inv.Retired,
		); err != nil {
			return nil, fmt.Errorf("scan sensor inventory row: %w", err)
		}
		inv.Unit = unit
		inv.ChipType = configcompose.ChipTypeFromName(chipName)
		inv.I2CAddress = uint32(i2cAddress)
		inv.SensorType = sensorTypeFromDBName(sensorTypeName)

		var hops []MuxHop
		if err := json.Unmarshal(muxPathJSON, &hops); err != nil {
			return nil, fmt.Errorf("unmarshal mux_path for sensor %d: %w", inv.SensorID, err)
		}
		inv.MuxPath = make([]*configpb.MuxHop, len(hops))
		for i, h := range hops {
			inv.MuxPath[i] = &configpb.MuxHop{MuxAddress: h.MuxAddress, MuxChannel: h.MuxChannel}
		}

		inventory = append(inventory, inv)
	}
	return inventory, rows.Err()
}

// sensorTypeFromDBName converts a sensor_type.name DB value to its
// firmwarepb.SensorType -- mirrors leaflab/api/repository.go's own
// sensorTypeFromName exactly, so ListSensorInventoryForBoard resolves the
// same firmwarepb.SensorType value leaflab-api's copy would for the same
// sensor_type.name row.
func sensorTypeFromDBName(name string) firmwarepb.SensorType {
	v, ok := firmwarepb.SensorType_value["SENSOR_TYPE_"+strings.ToUpper(name)]
	if !ok {
		return firmwarepb.SensorType_SENSOR_TYPE_UNKNOWN
	}
	return firmwarepb.SensorType(v)
}

// GetLatestAcceptedConfig returns the highest-version accepted config for a
// board -- leaflab/configcompose.ComposeDesiredSensors' second input.
// Returns nil, nil if no accepted config exists. Byte-identical query to
// leaflab/api/repository.go's own GetLatestAcceptedConfig.
func (r *Repository) GetLatestAcceptedConfig(ctx context.Context, deviceID string) (*configpb.DeviceConfig, error) {
	var jsonBytes []byte
	err := r.db.QueryRow(ctx, `
		SELECT dc.config_json
		FROM device_config dc
		JOIN board b ON b.board_id = dc.board_id
		WHERE b.device_id = $1
		  AND dc.accepted = TRUE
		ORDER BY dc.version DESC
		LIMIT 1
	`, deviceID).Scan(&jsonBytes)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get latest config for %s: %w", deviceID, err)
	}

	var cfg configpb.DeviceConfig
	if err := protojson.Unmarshal(jsonBytes, &cfg); err != nil {
		return nil, fmt.Errorf("unmarshal stored config for %s: %w", deviceID, err)
	}
	return &cfg, nil
}

// ListOpenChanges returns the board's unrejected owner changes.
func (r *Repository) ListOpenChanges(ctx context.Context, boardID int64) ([]configcompose.DesiredChange, error) {
	return desiredstate.OpenChanges(ctx, r.db, boardID)
}

// ListHoldStates returns which of the board's sensors hold their name and hardware.
func (r *Repository) ListHoldStates(ctx context.Context, boardID int64) (map[int64]configcompose.HoldState, error) {
	return desiredstate.HoldStates(ctx, r.db, boardID)
}

// standingConfig matches the device_config rows the board has not rejected for
// their content. $2 is desiredstate.StaleVersion in every query using it.
const standingConfig = `(accepted OR acked_at IS NULL OR rejection_reason = $2)`

// GetLatestSentConfig returns the newest config the board has not rejected for
// its content, or nil if there is none.
func (r *Repository) GetLatestSentConfig(ctx context.Context, boardID int64) (*SentConfig, error) {
	var jsonBytes []byte
	var version int64
	var out SentConfig
	err := r.db.QueryRow(ctx, `
		SELECT config_json, version, accepted, acked_at IS NOT NULL
		FROM device_config
		WHERE board_id = $1 AND version > 0 AND `+standingConfig+`
		ORDER BY version DESC
		LIMIT 1
	`, boardID, desiredstate.StaleVersion).Scan(&jsonBytes, &version, &out.Accepted, &out.Acked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get latest sent config for board %d: %w", boardID, err)
	}
	out.Config = &configpb.DeviceConfig{}
	if err := protojson.Unmarshal(jsonBytes, out.Config); err != nil {
		return nil, fmt.Errorf("unmarshal config for board %d: %w", boardID, err)
	}
	// config_json is stored before the version is assigned.
	out.Config.Version = uint64(version)
	return &out, nil
}

// MarkChangesReflected records that an existing config version already carries
// the board's open changes.
func (r *Repository) MarkChangesReflected(ctx context.Context, boardID, version int64, accepted bool) error {
	if err := desiredstate.MarkOpenSent(ctx, r.db, boardID, version); err != nil {
		return err
	}
	if !accepted {
		return nil
	}
	return desiredstate.MarkAccepted(ctx, r.db, boardID, version)
}

// unansweredRetirementSQL is true of a board b with a retired sensor and no
// answered config sent since. A stale_version answer counts as none.
const unansweredRetirementSQL = `EXISTS (
	SELECT 1 FROM sensor_retirement_history h
	JOIN sensor s ON s.sensor_id = h.sensor_id
	WHERE s.board_id = b.board_id AND h.valid_to IS NULL
	  AND NOT EXISTS (SELECT 1 FROM device_config d
	                  WHERE d.board_id = b.board_id AND d.pushed_at >= h.valid_from
	                    AND d.acked_at IS NOT NULL
	                    AND d.rejection_reason IS DISTINCT FROM '` + desiredstate.StaleVersion + `'))`

// ListBoardsAwaitingAnswer returns the online boards with an owner change the
// board has neither accepted nor rejected. Online means heard from, or read
// from, within onlineWindow.
func (r *Repository) ListBoardsAwaitingAnswer(ctx context.Context, onlineWindow time.Duration) ([]PendingBoard, error) {
	rows, err := r.db.Query(ctx, `
		SELECT b.board_id, b.device_id
		FROM board b
		WHERE (EXISTS (SELECT 1 FROM sensor_desired_change c
		               WHERE c.board_id = b.board_id AND c.valid_to IS NULL AND c.accepted_at IS NULL)
		       OR `+unansweredRetirementSQL+`)
		  AND (b.last_seen_at > NOW() - make_interval(secs => $1)
		       OR EXISTS (SELECT 1 FROM sensor s
		                  JOIN sensor_reading sr ON sr.sensor_id = s.sensor_id
		                  WHERE s.board_id = b.board_id
		                    AND sr.recorded_at > NOW() - make_interval(secs => $1)))
		ORDER BY b.board_id
	`, onlineWindow.Seconds())
	if err != nil {
		return nil, fmt.Errorf("list boards awaiting an answer: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[PendingBoard])
	if err != nil {
		return nil, fmt.Errorf("scan boards awaiting an answer: %w", err)
	}
	return out, nil
}

// GetCorrectivePushState reads NFR4's two guard columns (migration 016) for
// a sensor: attempts bounds the sequential/reconnect-storm guard at 3;
// outstandingVersion is non-nil while a corrective push for this sensor is
// issued but not yet acked (the concurrent guard).
func (r *Repository) GetCorrectivePushState(ctx context.Context, sensorID int64) (attempts int32, outstandingVersion *int64, err error) {
	err = r.db.QueryRow(ctx, `
		SELECT corrective_push_attempts, corrective_push_outstanding_version
		FROM sensor
		WHERE sensor_id = $1
	`, sensorID).Scan(&attempts, &outstandingVersion)
	if err != nil {
		return 0, nil, fmt.Errorf("get corrective push state for sensor %d: %w", sensorID, err)
	}
	return attempts, outstandingVersion, nil
}

// InsertCorrectiveConfigNextVersion atomically assigns the next
// device_config.version for boardID, inserts the corrective config row,
// increments sensor.corrective_push_attempts, and sets
// sensor.corrective_push_outstanding_version to that version -- one
// transaction. The version comes from desiredstate.InsertConfig, as
// leaflab-api's does, so the two never land on the same one.
//
// Scaffold note: this method is the atomic write primitive NFR4's guards
// need; deciding *when* to call it (drift detection, the guard checks
// themselves) is leaflab/processor/convergence.go's Implementation-phase
// job.
func (r *Repository) InsertCorrectiveConfigNextVersion(ctx context.Context, boardID, sensorID int64, configJSON []byte) (version int64, err error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin corrective config tx for board %d: %w", boardID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	version, err = desiredstate.InsertConfig(ctx, tx, boardID, configJSON, 0)
	if err != nil {
		return 0, err
	}

	if err := desiredstate.MarkOpenSent(ctx, tx, boardID, version); err != nil {
		return 0, err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE sensor
		SET corrective_push_attempts = corrective_push_attempts + 1,
		    corrective_push_outstanding_version = $2
		WHERE sensor_id = $1
	`, sensorID, version); err != nil {
		return 0, fmt.Errorf("update corrective push state for sensor %d: %w", sensorID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit corrective config tx for board %d: %w", boardID, err)
	}
	return version, nil
}

// MarkFirmwareApprovalInstalled closes the board's pending approval when its
// release is the running build; otherwise it changes nothing.
func (r *Repository) MarkFirmwareApprovalInstalled(ctx context.Context, boardID int64, runningBuild uint64) error {
	if _, err := r.db.Exec(ctx, `
		UPDATE firmware_release_approval a SET state = 'installed', state_changed_at = NOW()
		FROM firmware_release fr
		WHERE fr.firmware_release_id = a.firmware_release_id
		  AND a.board_id = $1 AND a.state = 'pending' AND fr.build_number = $2
	`, boardID, int64(runningBuild)); err != nil {
		return fmt.Errorf("mark firmware approval installed for board %d: %w", boardID, err)
	}
	return nil
}

// InsertFirmwareReport appends one board_firmware_report row. Empty strings
// and zero build/mark values are stored as NULL (not reported).
func (r *Repository) InsertFirmwareReport(ctx context.Context, boardID int64, rep FirmwareReportRow) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO board_firmware_report
			(board_id, running_build, hardware_target, trust_anchor_marker, anti_rollback_mark,
			 dev_ota, last_update_result, last_update_reason, login_kind, last_connect_at)
		VALUES ($1, NULLIF($2, 0), NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, 0),
		        $6, NULLIF($7, ''), NULLIF($8, ''), $9, $10)
	`, boardID, int64(rep.RunningBuild), rep.HardwareTarget, rep.TrustAnchorMarker, int64(rep.AntiRollbackMark),
		rep.DevOTA, rep.LastUpdateResult, rep.LastUpdateReason, rep.LoginKind, rep.ConnectedAt)
	if err != nil {
		return fmt.Errorf("insert firmware report for board %d: %w", boardID, err)
	}
	return nil
}
