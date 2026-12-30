package main

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
)

// AddSensorChip and RewireChip refuse what the board cannot apply but change
// nothing yet.

func (s *LeafLabAPIServer) AddSensorChip(ctx context.Context, req *pb.AddSensorChipRequest) (*pb.AddSensorChipResponse, error) {
	if err := s.authorizeSensorChange(ctx, req.BoardId); err != nil {
		return nil, err
	}
	sub, err := addChipSubmission(req)
	if err != nil {
		return nil, err
	}
	in, err := s.boardComposeInput(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	if _, err := ValidateSensorChange(in, sub); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "adding a sensor chip is not supported yet")
}

func (s *LeafLabAPIServer) RewireChip(ctx context.Context, req *pb.RewireChipRequest) (*pb.RewireChipResponse, error) {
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
	in, err := s.boardComposeInput(ctx, boardID)
	if err != nil {
		return nil, err
	}
	sub, err := rewireSubmission(in, req)
	if err != nil {
		return nil, err
	}
	if _, err := ValidateSensorChange(in, sub); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "rewiring a chip is not supported yet")
}

func (s *LeafLabAPIServer) boardComposeInput(ctx context.Context, boardID int64) (configcompose.ComposeInput, error) {
	deviceID, err := s.repo.GetBoardDeviceID(ctx, boardID)
	if err != nil {
		return configcompose.ComposeInput{}, status.Errorf(codes.Internal, "get device for board: %v", err)
	}
	return s.composeInput(ctx, boardID, deviceID)
}
