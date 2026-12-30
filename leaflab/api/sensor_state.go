package main

import (
	"context"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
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

// disabledSensorIDs is the sensors the board's last accepted config disables.
// A change still waiting or rejected does not count.
func (s *LeafLabAPIServer) disabledSensorIDs(ctx context.Context, boardID int64, deviceID string) (map[int64]bool, error) {
	accepted, err := s.repo.GetLatestAcceptedConfig(ctx, deviceID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get latest accepted config: %v", err)
	}
	if !slices.ContainsFunc(accepted.GetSensors(), isDisabled) {
		return nil, nil
	}
	// The inventory is what ties a config entry to a sensor_id.
	inventory, err := s.repo.ListSensorInventoryForBoard(ctx, boardID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor inventory: %v", err)
	}
	kept, dropped := configcompose.Resolve(configcompose.ComposeInput{
		Inventory:    inventory,
		LastAccepted: accepted.GetSensors(),
	})
	out := map[int64]bool{}
	for _, c := range append(kept, dropped...) {
		if isDisabled(c.Config) {
			out[c.SensorID] = true
		}
	}
	return out, nil
}

func isDisabled(c *configpb.SensorConfig) bool { return c.Enabled != nil && !c.GetEnabled() }

// lastHeardProto is unset for a sensor that has never been read.
func lastHeardProto(at *time.Time) *timestamppb.Timestamp {
	if at == nil {
		return nil
	}
	return timestamppb.New(*at)
}
