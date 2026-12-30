package main

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// AddSensorChip and RewireChip authorize the caller but change nothing yet.

func (s *LeafLabAPIServer) AddSensorChip(ctx context.Context, req *pb.AddSensorChipRequest) (*pb.AddSensorChipResponse, error) {
	if _, err := s.authorizeBoardWrite(ctx, req.BoardId); err != nil {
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
	if _, err := s.authorizeBoardWrite(ctx, boardID); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "rewiring a chip is not supported yet")
}
