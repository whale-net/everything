package main

// setup_proposals.go holds approval-gated setup-agent change proposals: the
// agent proposes one exact change, the proposing user alone approves or
// declines it on a LeafLab page, and one approval applies the stored change
// once. The feature is off unless LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED is
// true; while off every proposal RPC stays refused.

import (
	"context"
	"strings"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const envSetupAgentChangesEnabled = "LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED"

// setupAgentChangesEnabledFromEnv reads the proposal feature flag, off by
// default. Only the exact value "true" enables it.
func setupAgentChangesEnabledFromEnv(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), "true")
}

// setupProposal is one stored proposal row. ChangePayload is the exact
// protojson-encoded change, frozen at creation.
type setupProposal struct {
	ProposalID        int64
	UserID            int64
	BoardID           int64
	Kind              pb.SetupChangeProposalKind
	ChangePayload     []byte
	RetireSensorIDs   []int64
	State             pb.SetupChangeProposalState
	Result            string
	ResultingChangeID *int64
	CreatedAt         time.Time
	DecidedAt         *time.Time
	AppliedAt         *time.Time
}

// setupProposalStore is the storage behind the proposal RPCs. Repository
// implements it; the handlers discover it with a type assertion so existing
// repository fakes stay untouched until they opt in.
type setupProposalStore interface {
	CreateSetupChangeProposal(ctx context.Context, p setupProposal) (int64, error)
	GetSetupChangeProposal(ctx context.Context, proposalID int64) (setupProposal, bool, error)
	ListSetupChangeProposals(ctx context.Context, userID, boardID int64) ([]setupProposal, error)
	// TransitionSetupChangeProposal moves a pending proposal to toState at most
	// once, storing result and any resulting change id. found=false means the
	// proposal was not pending (already decided).
	TransitionSetupChangeProposal(ctx context.Context, proposalID int64, toState pb.SetupChangeProposalState, result string, changeID *int64) (bool, error)
}

// ProposeSetupChange records a change proposal for the calling user to
// approve on a LeafLab page. Implemented in the Implementation lane.
func (s *LeafLabAPIServer) ProposeSetupChange(ctx context.Context, req *pb.ProposeSetupChangeRequest) (*pb.ProposeSetupChangeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ProposeSetupChange is not implemented yet")
}

// GetSetupChangeProposal returns one of the calling user's proposals.
func (s *LeafLabAPIServer) GetSetupChangeProposal(ctx context.Context, req *pb.GetSetupChangeProposalRequest) (*pb.GetSetupChangeProposalResponse, error) {
	return nil, status.Error(codes.Unimplemented, "GetSetupChangeProposal is not implemented yet")
}

// ListSetupChangeProposals returns the calling user's proposals, newest first.
func (s *LeafLabAPIServer) ListSetupChangeProposals(ctx context.Context, req *pb.ListSetupChangeProposalsRequest) (*pb.ListSetupChangeProposalsResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ListSetupChangeProposals is not implemented yet")
}

// ApproveSetupChange applies the stored proposal once, for the proposing user
// only. Implemented in the Implementation lane.
func (s *LeafLabAPIServer) ApproveSetupChange(ctx context.Context, req *pb.ApproveSetupChangeRequest) (*pb.ApproveSetupChangeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ApproveSetupChange is not implemented yet")
}

// DeclineSetupChange marks the stored proposal declined, for the proposing
// user only.
func (s *LeafLabAPIServer) DeclineSetupChange(ctx context.Context, req *pb.DeclineSetupChangeRequest) (*pb.DeclineSetupChangeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "DeclineSetupChange is not implemented yet")
}
