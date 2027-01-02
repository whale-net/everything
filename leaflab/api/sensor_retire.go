package main

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// RetireSensor retires one sensor and sends the board its config without it,
// which may be empty. A config the broker does not take is sent again by
// leaflab-processor, so the retirement stands.
func (s *LeafLabAPIServer) RetireSensor(ctx context.Context, req *pb.RetireSensorRequest) (*pb.RetireSensorResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	boardID, ok, err := s.repo.GetBoardIDForSensor(ctx, req.SensorId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "sensor lookup: %v", err)
	}
	if !ok {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", req.SensorId)
	}
	if err := s.authorizeSensorChange(ctx, boardID); err != nil {
		return nil, err
	}
	defer s.lockBoardWrite(boardID)()
	deviceID, in, err := s.boardComposeInput(ctx, boardID)
	if err != nil {
		return nil, err
	}

	cfg := &configpb.DeviceConfig{
		DeviceId: deviceID,
		Sensors:  configcompose.Compose(configcompose.WithSensorRetired(in, req.SensorId)),
	}
	configJSON, err := protojson.Marshal(cfg)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "protojson marshal: %v", err)
	}
	version, err := s.repo.RetireSensor(ctx, boardID, req.SensorId, configJSON)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "retire sensor: %v", err)
	}
	if version == 0 {
		return &pb.RetireSensorResponse{}, nil
	}
	recs, err := s.sensorRetireRecords(ctx, boardID, []int64{req.SensorId}, in.Inventory)
	if err != nil {
		return nil, err
	}
	if err := s.recordBoardChanges(ctx, recs...); err != nil {
		return nil, err
	}
	cfg.Version = uint64(version)
	if err := s.publishDeviceConfig(ctx, cfg); err != nil {
		s.logger.Warn("sensor retired but config not sent, will be sent again",
			"device_id", deviceID, "sensor_id", req.SensorId, "version", version, "err", err)
		return &pb.RetireSensorResponse{}, nil
	}
	s.logger.Info("sensor retired", "device_id", deviceID, "sensor_id", req.SensorId, "version", version)
	return &pb.RetireSensorResponse{}, nil
}

// RetireSensor retires the sensor and records the config that leaves it out, in
// one transaction. It returns version 0 if the sensor was already retired.
func (r *Repository) RetireSensor(ctx context.Context, boardID, sensorID int64, configJSON []byte) (int64, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin retire tx for sensor %d: %w", sensorID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	if err := desiredstate.LockBoardVersions(ctx, tx, boardID); err != nil {
		return 0, err
	}
	retired, err := desiredstate.RetiredSensorIDs(ctx, tx, boardID)
	if err != nil {
		return 0, err
	}
	if retired[sensorID] {
		return 0, nil
	}
	version, err := desiredstate.InsertConfig(ctx, tx, boardID, configJSON, 0)
	if err != nil {
		return 0, err
	}
	if err := desiredstate.Retire(ctx, tx, []int64{sensorID}); err != nil {
		return 0, err
	}
	if err := desiredstate.MarkOpenSent(ctx, tx, boardID, version); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit retire tx for sensor %d: %w", sensorID, err)
	}
	return version, nil
}
