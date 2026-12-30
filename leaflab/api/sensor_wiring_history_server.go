package main

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// GetSensorWiringHistory returns where a sensor has been wired, newest first.
// Signed-in users may read any sensor; a credential only its owner's.
func (s *LeafLabAPIServer) GetSensorWiringHistory(ctx context.Context, req *pb.GetSensorWiringHistoryRequest) (*pb.GetSensorWiringHistoryResponse, error) {
	boardID, exists, err := s.repo.GetBoardIDForSensor(ctx, req.SensorId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "check sensor: %v", err)
	}
	if !exists {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", req.SensorId)
	}
	if err := s.requireOwnBoardForCredential(ctx, boardID); err != nil {
		return nil, err
	}
	periods, err := s.repo.ListSensorWiringHistory(ctx, req.SensorId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list wiring history: %v", err)
	}
	resp := &pb.GetSensorWiringHistoryResponse{Periods: make([]*pb.WiringPeriod, 0, len(periods))}
	for _, p := range periods {
		out := &pb.WiringPeriod{I2CAddress: p.I2CAddress, MuxPath: p.MuxPath, ValidFrom: timestamppb.New(p.ValidFrom)}
		if p.ValidTo != nil {
			out.ValidTo = timestamppb.New(*p.ValidTo)
		}
		resp.Periods = append(resp.Periods, out)
	}
	return resp, nil
}
