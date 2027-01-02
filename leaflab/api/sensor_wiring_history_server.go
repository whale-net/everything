package main

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// GetSensorWiringHistory returns where a sensor has been wired, newest first.
// Only the owner's history from the start of their ownership is returned.
func (s *LeafLabAPIServer) GetSensorWiringHistory(ctx context.Context, req *pb.GetSensorWiringHistoryRequest) (*pb.GetSensorWiringHistoryResponse, error) {
	v, err := s.visibleSensor(ctx, req.SensorId)
	if err != nil {
		return nil, err
	}
	if !v.OwnerViews() {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", req.SensorId)
	}
	supportReq, supportActive, err := s.resolveSupportForRequest(ctx)
	if err != nil {
		return nil, err
	}
	if supportActive {
		if err := s.recordSupportViews(ctx, supportReq, s.supportSensorView(ctx, req.SensorId, "")); err != nil {
			return nil, err
		}
	}
	periods, err := s.repo.ListSensorWiringHistory(ctx, req.SensorId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list wiring history: %v", err)
	}
	resp := &pb.GetSensorWiringHistoryResponse{Periods: make([]*pb.WiringPeriod, 0, len(periods))}
	for _, p := range periods {
		from, ok := v.ClampPeriod(p.ValidFrom, p.ValidTo)
		if !ok {
			continue
		}
		out := &pb.WiringPeriod{I2CAddress: p.I2CAddress, MuxPath: p.MuxPath, ValidFrom: timestamppb.New(from)}
		if p.ValidTo != nil {
			out.ValidTo = timestamppb.New(*p.ValidTo)
		}
		resp.Periods = append(resp.Periods, out)
	}
	return resp, nil
}
