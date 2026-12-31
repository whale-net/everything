package sensoringest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Per-sensor history a board report writes after its sensor upsert.

// UpsertSensorLabel records a name in sensor_name_history.
// If the current open label already has this name, it is a no-op.
// Otherwise it closes the open label and opens a new one.
func UpsertSensorLabel(ctx context.Context, db *pgxpool.Pool, sensorID int64, name string) error {
	var currentName string
	err := db.QueryRow(ctx, `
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
		if _, err := db.Exec(ctx, `
			UPDATE sensor_name_history SET valid_to = NOW() WHERE sensor_id = $1 AND valid_to IS NULL
		`, sensorID); err != nil {
			return fmt.Errorf("close label for sensor %d: %w", sensorID, err)
		}
	}

	if _, err := db.Exec(ctx, `
		INSERT INTO sensor_name_history (sensor_id, name) VALUES ($1, $2)
	`, sensorID, name); err != nil {
		return fmt.Errorf("insert label for sensor %d: %w", sensorID, err)
	}
	return nil
}

// UpsertSensorHWHistory records the sensor's wiring (I2C address and mux path),
// closing the open period and opening the next in one transaction when either
// changed. A report without an address says nothing about the wiring.
func UpsertSensorHWHistory(ctx context.Context, db *pgxpool.Pool, sensorID int64, hw *HardwareAddress) error {
	if hw == nil || hw.I2CAddress == 0 {
		return nil
	}
	muxJSON, err := json.Marshal(hw.MuxHops())
	if err != nil {
		return fmt.Errorf("marshal mux_path for hw history: %w", err)
	}
	address := int32(hw.I2CAddress)

	tx, err := db.Begin(ctx)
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

// SetSensorChipID looks up a sensor_chip by name and sets sensor.sensor_chip_id.
// No-op if chip name is empty or not found in catalog.
func SetSensorChipID(ctx context.Context, db *pgxpool.Pool, sensorID int64, chipModel string) error {
	if chipModel == "" {
		return nil
	}
	_, err := db.Exec(ctx, `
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
