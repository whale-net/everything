package main

import (
	"context"
	"errors"

	"github.com/whale-net/everything/leaflab/configcompose"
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

func (r *Repository) SubmitSensorChange(context.Context, sensorChangeWrite) (int64, int64, error) {
	return 0, 0, errSensorChangeStoreUnimplemented
}

func (r *Repository) GetSensorChange(context.Context, int64) (sensorchange.Record, bool, error) {
	return sensorchange.Record{}, false, errSensorChangeStoreUnimplemented
}

func (r *Repository) ListSensorChanges(context.Context, int64) ([]sensorchange.Record, error) {
	return nil, errSensorChangeStoreUnimplemented
}

func (r *Repository) ListSensorWiringHistory(context.Context, int64) ([]sensorchange.WiringPeriod, error) {
	return nil, errSensorChangeStoreUnimplemented
}

func (r *Repository) ListChipTypes(context.Context) ([]chipTypeRow, error) {
	return nil, errSensorChangeStoreUnimplemented
}
