package main

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/enrolment"
)

// GetEnrolmentCodeStatus tells a code's issuer what became of it. Anyone else
// gets NotFound, so handles cannot be probed.
func (s *LeafLabAPIServer) GetEnrolmentCodeStatus(ctx context.Context, req *pb.GetEnrolmentCodeStatusRequest) (*pb.GetEnrolmentCodeStatusResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	callerUserID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	row, found, err := s.repo.GetEnrolmentCode(ctx, req.CodeId, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get enrolment code: %v", err)
	}
	if !found {
		return nil, status.Errorf(codes.NotFound, "enrolment code %d not found", req.CodeId)
	}
	now := time.Now()
	resp := &pb.GetEnrolmentCodeStatusResponse{State: enrolmentCodeState(row, now)}
	if resp.State != pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED || row.BoardID == nil {
		return resp, nil
	}
	// A board the issuer no longer owns is hidden, including its id and state.
	if !row.IssuerOwnsBoard {
		return resp, nil
	}
	resp.BoardId, resp.DeviceId = row.BoardID, row.DeviceID
	owned := VisibleBoard{BoardID: *row.BoardID, DeviceID: row.DeviceID}
	if row.HistoryFrom != nil {
		owned.HistoryFrom = *row.HistoryFrom
	}
	// A reading from before the current ownership counts as no reading.
	resp.ReportingState = reportingState(historyWindowTime(owned, row.LastReadingAt), now)
	return resp, nil
}

func enrolmentCodeState(row EnrolmentCodeRow, now time.Time) pb.EnrolmentCodeState {
	switch {
	case row.ConsumedAt != nil:
		return pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED
	case row.InvalidatedAt != nil || row.FailedAttempts >= enrolment.MaxFailedAttempts:
		return pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_LOCKED_OUT
	case !now.Before(row.ExpiresAt):
		return pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_EXPIRED
	default:
		return pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_UNUSED
	}
}
