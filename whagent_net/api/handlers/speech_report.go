// GetSpeechReport aggregates speech_usage by UTC period and direction for the
// caller, plus the count of unknown costs older than a day.
package handlers

import (
	"context"
	"time"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// staleSpeechUnknownThreshold is how old a NULL-cost speech request must be
// before it counts toward the page's warning; independent of the chosen period.
const staleSpeechUnknownThreshold = 24 * time.Hour

// GetSpeechReport returns the caller's speech report for the requested period
// and the stale-unknown count. Private sessions the caller may not read are
// excluded by requestVisibility.
func (s *SessionServer) GetSpeechReport(ctx context.Context, req *pb.GetSpeechReportRequest) (*pb.GetSpeechReportResponse, error) {
	period, err := usagePeriodFromProto(req.GetPeriod())
	if err != nil {
		return nil, err
	}
	if s.speechStore == nil {
		return nil, status.Error(codes.Internal, "speech store not configured")
	}
	vis := s.requestVisibility(ctx)
	rep, err := s.speechStore.SpeechReport(ctx, period, vis)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "speech report: %v", err)
	}
	stale, err := s.speechStore.CountStaleUnknown(ctx, vis, staleSpeechUnknownThreshold)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "speech stale unknown count: %v", err)
	}

	resp := &pb.GetSpeechReportResponse{StaleUnknownCount: stale}
	for _, r := range rep.Rows {
		resp.Rows = append(resp.Rows, speechUsageRowToProto(r))
	}
	for _, t := range rep.Totals {
		resp.Totals = append(resp.Totals, speechUsageRowToProto(t))
	}
	return resp, nil
}

func speechUsageRowToProto(r session.SpeechUsageReportRow) *pb.SpeechUsageRow {
	return &pb.SpeechUsageRow{
		PeriodStart:         r.PeriodStart,
		Direction:           speechDirectionToProto(r.Direction),
		KnownCostUsd:        r.KnownCostUSD,
		Requests:            r.Requests,
		UnknownCostRequests: r.UnknownCostRequests,
	}
}

func speechDirectionToProto(d session.SpeechDirection) pb.SpeechDirection {
	switch d {
	case session.SpeechToText:
		return pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT
	case session.TextToSpeech:
		return pb.SpeechDirection_SPEECH_DIRECTION_TEXT_TO_SPEECH
	default:
		return pb.SpeechDirection_SPEECH_DIRECTION_UNSPECIFIED
	}
}
