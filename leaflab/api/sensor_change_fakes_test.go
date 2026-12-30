package main

import (
	"context"

	"github.com/whale-net/everything/leaflab/sensorchange"
)

func (f *fakeRepository) SubmitSensorChange(_ context.Context, in sensorChangeWrite) (int64, int64, error) {
	f.sensorChanges = append(f.sensorChanges, in)
	n := int64(len(f.sensorChanges))
	return n, n, nil
}

func (f *fakeRepository) GetSensorChange(context.Context, int64) (sensorchange.Record, bool, error) {
	return sensorchange.Record{}, false, nil
}

func (f *fakeRepository) ListSensorChanges(context.Context, int64) ([]sensorchange.Record, error) {
	return nil, nil
}

func (f *fakeRepository) ListSensorWiringHistory(context.Context, int64) ([]sensorchange.WiringPeriod, error) {
	return nil, nil
}

func (f *fakeRepository) ListChipTypes(context.Context) ([]chipTypeRow, error) {
	return []chipTypeRow{{Name: "SHT3x", Measurements: []chipMeasurementRow{
		{TypeName: "humidity", Unit: "%"}, {TypeName: "temperature", Unit: "C"},
	}}}, nil
}

func (f *fakeRepository) RetireSensor(context.Context, int64, int64, []byte) (int64, error) {
	return 1, nil
}
