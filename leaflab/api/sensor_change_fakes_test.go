package main

import (
	"context"

	"github.com/whale-net/everything/leaflab/sensorchange"
)

func (f *fakeRepository) SubmitSensorChange(context.Context, sensorChangeWrite) (int64, int64, error) {
	return 0, 0, errSensorChangeStoreUnimplemented
}

func (f *fakeRepository) GetSensorChange(context.Context, int64) (sensorchange.Record, bool, error) {
	return sensorchange.Record{}, false, errSensorChangeStoreUnimplemented
}

func (f *fakeRepository) ListSensorChanges(context.Context, int64) ([]sensorchange.Record, error) {
	return nil, errSensorChangeStoreUnimplemented
}

func (f *fakeRepository) ListSensorWiringHistory(context.Context, int64) ([]sensorchange.WiringPeriod, error) {
	return nil, errSensorChangeStoreUnimplemented
}

func (f *fakeRepository) ListChipTypes(context.Context) ([]chipTypeRow, error) {
	return nil, errSensorChangeStoreUnimplemented
}
