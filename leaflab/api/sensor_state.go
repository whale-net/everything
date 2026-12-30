package main

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// SensorStateOf is the one rule telling sensors apart: retired once retired,
// otherwise inactive when missing from the board's most recent sensor report,
// otherwise active. Board connectivity and readings play no part.
func SensorStateOf(retired, missingFromReport bool) pb.SensorState {
	switch {
	case retired:
		return pb.SensorState_SENSOR_STATE_RETIRED
	case missingFromReport:
		return pb.SensorState_SENSOR_STATE_INACTIVE
	default:
		return pb.SensorState_SENSOR_STATE_ACTIVE
	}
}

// Columns feeding SensorStateOf, for a query that has sensor aliased as s.
const (
	sensorRetiredSQL = `EXISTS (SELECT 1 FROM sensor_retirement_history rh
		WHERE rh.sensor_id = s.sensor_id AND rh.valid_to IS NULL)`
	sensorMissingFromReportSQL = `EXISTS (SELECT 1 FROM sensor_report_absence_history ah
		WHERE ah.sensor_id = s.sensor_id AND ah.valid_to IS NULL)`
)

// lastHeardProto is unset for a sensor that has never been read.
func lastHeardProto(at *time.Time) *timestamppb.Timestamp {
	if at == nil {
		return nil
	}
	return timestamppb.New(*at)
}
