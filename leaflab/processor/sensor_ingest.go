package main

import (
	"context"

	"github.com/whale-net/everything/leaflab/sensoringest"
)

// The sensor report write path lives in leaflab/sensoringest so the API's
// two-owner tests can drive it; these names keep the processor's call sites.
type (
	MuxHop          = sensoringest.MuxHop
	HardwareAddress = sensoringest.HardwareAddress
	ReportedSensor  = sensoringest.ReportedSensor
	SensorUpsert    = sensoringest.SensorUpsert
)

// positionKey identifies a hardware position; "" when hw carries no address.
func positionKey(hw *HardwareAddress) string {
	return sensoringest.PositionKey(hw)
}

// UpsertSensorLabel records a name in sensor_name_history; see sensoringest.UpsertSensorLabel.
func (r *Repository) UpsertSensorLabel(ctx context.Context, sensorID int64, name string) error {
	return sensoringest.UpsertSensorLabel(ctx, r.db, sensorID, name)
}

// UpsertSensorHWHistory records a sensor's wiring; see sensoringest.UpsertSensorHWHistory.
func (r *Repository) UpsertSensorHWHistory(ctx context.Context, sensorID int64, hw *HardwareAddress) error {
	return sensoringest.UpsertSensorHWHistory(ctx, r.db, sensorID, hw)
}

// SetSensorChipID sets a sensor's chip from the catalog; see sensoringest.SetSensorChipID.
func (r *Repository) SetSensorChipID(ctx context.Context, sensorID int64, chipModel string) error {
	return sensoringest.SetSensorChipID(ctx, r.db, sensorID, chipModel)
}

// UpsertSensors writes the sensors of one board report; see sensoringest.UpsertSensors.
func (r *Repository) UpsertSensors(ctx context.Context, boardID int64, reported []ReportedSensor) ([]SensorUpsert, error) {
	return sensoringest.UpsertSensors(ctx, r.db, boardID, reported)
}
