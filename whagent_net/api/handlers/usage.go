// GetSessionUsage (FR4/NFR5, issue #2238) is this file's read path:
// turns-used-of-turn-cap and cost-used-of-cost-cap, derived by summing
// committed `turn_usage` rows (session.UsageStore.Summary) against the
// caps on the session's pinned agent_definition -- the same summed-rows
// source cap evaluation already uses (whagent_net/worker/caps.go).
package handlers

import (
	"context"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetSessionUsage is a read path (FR4/NFR5): resolves the session
// (NOT_FOUND if unknown), reads the caps from the session's current SCD2
// agent assignment (session.AgentDefinitionStore.CurrentAssignment ->
// GetByID) through session.EffectiveMaxTurns/EffectiveMaxCostUSD, so a
// pinned session override wins and platform defaults fill zero-valued
// fields, and combines that with session.UsageStore.Summary --
// every figure summed fresh from committed turn_usage rows, never a
// separately-mutated counter. Authorization follows the same rule as
// GetSession/ReadTranscript: any authenticated caller may read any
// session's usage, no ownership check.
func (s *SessionServer) GetSessionUsage(ctx context.Context, req *pb.GetSessionUsageRequest) (*pb.GetSessionUsageResponse, error) {
	id, err := uuid.Parse(req.GetSessionId())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid session_id: %v", err)
	}

	sess, err := s.store.Sessions().GetByID(ctx, id)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get session: %v", err)
	}
	if sess == nil {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	if !s.canReadContext(ctx, sess) {
		return nil, status.Error(codes.NotFound, "session not found")
	}

	// A nil definition resolves through the session resolvers' platform defaults.
	var def session.AgentDefinition
	assignment, err := s.store.AgentDefinitions().CurrentAssignment(ctx, id)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get current agent assignment: %v", err)
	}
	if assignment != nil {
		defPtr, err := s.store.AgentDefinitions().GetByID(ctx, assignment.AgentDefinitionID)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "get agent definition: %v", err)
		}
		if defPtr != nil {
			def = *defPtr
		}
	}
	maxTurns := session.EffectiveMaxTurns(sess.MaxTurnsOverride, def)
	maxCostUSD := session.EffectiveMaxCostUSD(sess.MaxCostUSDOverride, def)

	summary, err := s.store.Usage().Summary(ctx, id)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "summarize usage: %v", err)
	}

	return &pb.GetSessionUsageResponse{
		Usage: &pb.SessionUsage{
			TurnsUsed:     int32(summary.TurnsUsed),
			TurnCap:       int32(maxTurns),
			CostUsd:       summary.CostUSD,
			CostCapUsd:    maxCostUSD,
			CostEstimated: summary.CostEstimated,

			WebSearchRequests:        summary.WebSearchRequests,
			WebSearchCountIncomplete: summary.WebSearchCountIncomplete,
		},
	}, nil
}

// GetUsageReport aggregates usage by UTC period, agent and model; any
// authenticated caller may call it.
func (s *SessionServer) GetUsageReport(ctx context.Context, req *pb.GetUsageReportRequest) (*pb.GetUsageReportResponse, error) {
	var period session.UsagePeriod
	switch req.GetPeriod() {
	case pb.UsagePeriod_USAGE_PERIOD_NONE:
		period = session.UsagePeriodNone
	case pb.UsagePeriod_USAGE_PERIOD_DAY:
		period = session.UsagePeriodDay
	case pb.UsagePeriod_USAGE_PERIOD_WEEK:
		period = session.UsagePeriodWeek
	case pb.UsagePeriod_USAGE_PERIOD_MONTH:
		period = session.UsagePeriodMonth
	case pb.UsagePeriod_USAGE_PERIOD_ALL_TIME:
		period = session.UsagePeriodAllTime
	default:
		return nil, status.Errorf(codes.InvalidArgument, "invalid period %d", req.GetPeriod())
	}

	vis := s.requestVisibility(ctx)
	q := session.UsageReportQuery{Period: period, ByAgent: req.GetByAgent(), ByModel: req.GetByModel(), Visibility: &vis}
	if req.GetFrom() != nil {
		t := req.GetFrom().AsTime()
		q.From = &t
	}
	if req.GetTo() != nil {
		t := req.GetTo().AsTime()
		q.To = &t
	}

	rep, err := s.store.Usage().UsageReport(ctx, q)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "usage report: %v", err)
	}

	resp := &pb.GetUsageReportResponse{
		Total: &pb.UsageTotals{
			PromptTokens:         rep.Total.PromptTokens,
			CompletionTokens:     rep.Total.CompletionTokens,
			CostUsd:              rep.Total.CostUSD,
			Turns:                rep.Total.Turns,
			CostIncludesEstimate: rep.Total.CostIncludesEstimate,
		},
	}
	for _, r := range rep.Rows {
		resp.Rows = append(resp.Rows, &pb.UsageRow{
			PeriodStart:          r.PeriodStart,
			AgentId:              r.AgentID,
			Model:                r.Model,
			PromptTokens:         r.PromptTokens,
			CompletionTokens:     r.CompletionTokens,
			CostUsd:              r.CostUSD,
			Turns:                r.Turns,
			CostIncludesEstimate: r.CostIncludesEstimate,
		})
	}
	return resp, nil
}
