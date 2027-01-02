package main

// setup_proposals.go holds approval-gated setup-agent change proposals: the
// agent proposes one exact change, the proposing user alone approves or
// declines it on a LeafLab page, and one approval applies the stored change
// once. The feature is off unless LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED is
// true; while off every proposal RPC stays refused.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const envSetupAgentChangesEnabled = "LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED"

const setupAgentChangesDisabledMsg = "the setup agent is read-only; use LeafLab's pages instead"

const setupAgentSettingOffMsg = "the setup agent is not allowed to change your configuration; " +
	"turn on \"Allow the setup agent to change my configuration\" in LeafLab's Settings page (/settings)"

// setupAgentChangesFlagKey carries the claim path's feature-flag decision to
// the propose handler so both layers agree.
type setupAgentChangesFlagKey struct{}

// setupAgentChangesEnabledFromEnv reads the proposal feature flag, off by
// default. Only the exact value "true" enables it.
func setupAgentChangesEnabledFromEnv(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), "true")
}

func (s *LeafLabAPIServer) setupAgentChangesEnabled(ctx context.Context) bool {
	if v, ok := ctx.Value(setupAgentChangesFlagKey{}).(bool); ok {
		return v
	}
	return setupAgentChangesEnabledFromEnv(os.Getenv(envSetupAgentChangesEnabled))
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

// setupProposalFinalizer lets an approval record its apply outcome after the
// atomic pending->approved claim. Repository implements it.
type setupProposalFinalizer interface {
	FinishSetupChangeProposal(ctx context.Context, proposalID int64, state pb.SetupChangeProposalState, result string, changeID *int64, appliedAt *time.Time) error
}

// setupProposalConfigStateStore exposes the latest config state for a board
// so a retirement can report whether the board has accepted it.
type setupProposalConfigStateStore interface {
	LatestDeviceConfigAccepted(ctx context.Context, boardID int64) (accepted, exists bool, err error)
}

func setupProposalKindText(k pb.SetupChangeProposalKind) string {
	switch k {
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD:
		return "rename_board"
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_SENSOR:
		return "rename_sensor"
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_SET_BOARD_LOCATION:
		return "set_board_location"
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_PLACE_SENSOR:
		return "place_sensor"
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP:
		return "add_sensor_chip"
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_REWIRE_CHIP:
		return "rewire_chip"
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR:
		return "retire_sensor"
	default:
		return ""
	}
}

func parseSetupProposalKind(text string) pb.SetupChangeProposalKind {
	switch text {
	case "rename_board":
		return pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD
	case "rename_sensor":
		return pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_SENSOR
	case "set_board_location":
		return pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_SET_BOARD_LOCATION
	case "place_sensor":
		return pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_PLACE_SENSOR
	case "add_sensor_chip":
		return pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP
	case "rewire_chip":
		return pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_REWIRE_CHIP
	case "retire_sensor":
		return pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR
	default:
		return pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_UNSPECIFIED
	}
}

func setupProposalStateText(s pb.SetupChangeProposalState) string {
	switch s {
	case pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING:
		return "pending"
	case pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED:
		return "approved"
	case pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED:
		return "declined"
	case pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED:
		return "refused"
	default:
		return "pending"
	}
}

func parseSetupProposalState(text string) pb.SetupChangeProposalState {
	switch text {
	case "pending":
		return pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING
	case "approved":
		return pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED
	case "declined":
		return pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED
	case "refused":
		return pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED
	default:
		return pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_UNSPECIFIED
	}
}

// -- Storage ------------------------------------------------------------------

// CreateSetupChangeProposal stores one frozen proposal and returns its id.
func (r *Repository) CreateSetupChangeProposal(ctx context.Context, p setupProposal) (int64, error) {
	kind := setupProposalKindText(p.Kind)
	if kind == "" {
		return 0, fmt.Errorf("setup change proposal: unknown kind %v", p.Kind)
	}
	state := setupProposalStateText(p.State)
	payload := p.ChangePayload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	retire := p.RetireSensorIDs
	if retire == nil {
		retire = []int64{}
	}
	var id int64
	if err := r.db.QueryRow(ctx, `
		INSERT INTO setup_change_proposal
			(leaflab_user_id, board_id, kind, change_payload, retire_sensor_ids, state, result, resulting_change_id)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, $8)
		RETURNING setup_change_proposal_id
	`, p.UserID, p.BoardID, kind, string(payload), retire, state, p.Result, p.ResultingChangeID).Scan(&id); err != nil {
		return 0, fmt.Errorf("create setup change proposal: %w", err)
	}
	return id, nil
}

// GetSetupChangeProposal returns one proposal by id.
func (r *Repository) GetSetupChangeProposal(ctx context.Context, proposalID int64) (setupProposal, bool, error) {
	var p setupProposal
	var kind, state string
	err := r.db.QueryRow(ctx, `
		SELECT setup_change_proposal_id, leaflab_user_id, board_id, kind, change_payload,
		       retire_sensor_ids, state, result, resulting_change_id,
		       created_at, decided_at, applied_at
		FROM setup_change_proposal
		WHERE setup_change_proposal_id = $1
	`, proposalID).Scan(
		&p.ProposalID, &p.UserID, &p.BoardID, &kind, &p.ChangePayload,
		&p.RetireSensorIDs, &state, &p.Result, &p.ResultingChangeID,
		&p.CreatedAt, &p.DecidedAt, &p.AppliedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return setupProposal{}, false, nil
		}
		return setupProposal{}, false, fmt.Errorf("get setup change proposal %d: %w", proposalID, err)
	}
	p.Kind = parseSetupProposalKind(kind)
	p.State = parseSetupProposalState(state)
	return p, true, nil
}

// ListSetupChangeProposals returns userID's proposals, newest first. A zero
// boardID lists all of their boards.
func (r *Repository) ListSetupChangeProposals(ctx context.Context, userID, boardID int64) ([]setupProposal, error) {
	rows, err := r.db.Query(ctx, `
		SELECT setup_change_proposal_id, leaflab_user_id, board_id, kind, change_payload,
		       retire_sensor_ids, state, result, resulting_change_id,
		       created_at, decided_at, applied_at
		FROM setup_change_proposal
		WHERE leaflab_user_id = $1 AND ($2 = 0 OR board_id = $2)
		ORDER BY created_at DESC, setup_change_proposal_id DESC
	`, userID, boardID)
	if err != nil {
		return nil, fmt.Errorf("list setup change proposals for user %d: %w", userID, err)
	}
	defer rows.Close()

	var out []setupProposal
	for rows.Next() {
		var p setupProposal
		var kind, state string
		if err := rows.Scan(
			&p.ProposalID, &p.UserID, &p.BoardID, &kind, &p.ChangePayload,
			&p.RetireSensorIDs, &state, &p.Result, &p.ResultingChangeID,
			&p.CreatedAt, &p.DecidedAt, &p.AppliedAt,
		); err != nil {
			return nil, fmt.Errorf("scan setup change proposal: %w", err)
		}
		p.Kind = parseSetupProposalKind(kind)
		p.State = parseSetupProposalState(state)
		out = append(out, p)
	}
	return out, rows.Err()
}

// TransitionSetupChangeProposal atomically moves a pending proposal to
// toState, returning found=false when it was no longer pending.
func (r *Repository) TransitionSetupChangeProposal(ctx context.Context, proposalID int64, toState pb.SetupChangeProposalState, result string, changeID *int64) (bool, error) {
	state := setupProposalStateText(toState)
	tag, err := r.db.Exec(ctx, `
		UPDATE setup_change_proposal
		SET state = $2,
		    result = $3,
		    resulting_change_id = $4,
		    decided_at = COALESCE(decided_at, NOW()),
		    applied_at = CASE WHEN $2 = 'approved' THEN COALESCE(applied_at, NOW()) ELSE applied_at END
		WHERE setup_change_proposal_id = $1 AND state = 'pending'
	`, proposalID, state, result, changeID)
	if err != nil {
		return false, fmt.Errorf("transition setup change proposal %d to %s: %w", proposalID, state, err)
	}
	return tag.RowsAffected() > 0, nil
}

// FinishSetupChangeProposal records the outcome of an approval that already
// claimed the proposal.
func (r *Repository) FinishSetupChangeProposal(ctx context.Context, proposalID int64, state pb.SetupChangeProposalState, result string, changeID *int64, appliedAt *time.Time) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE setup_change_proposal
		SET state = $2,
		    result = $3,
		    resulting_change_id = $4,
		    decided_at = COALESCE(decided_at, NOW()),
		    applied_at = $5::timestamptz
		WHERE setup_change_proposal_id = $1
	`, proposalID, setupProposalStateText(state), result, changeID, appliedAt)
	if err != nil {
		return fmt.Errorf("finish setup change proposal %d: %w", proposalID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("finish setup change proposal %d: %w", proposalID, pgx.ErrNoRows)
	}
	return nil
}

// LatestDeviceConfigAccepted reports whether boardID's newest device_config
// row was accepted.
func (r *Repository) LatestDeviceConfigAccepted(ctx context.Context, boardID int64) (accepted, exists bool, err error) {
	err = r.db.QueryRow(ctx, `
		SELECT accepted FROM device_config
		WHERE board_id = $1
		ORDER BY version DESC
		LIMIT 1
	`, boardID).Scan(&accepted)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("latest device config for board %d: %w", boardID, err)
	}
	return accepted, true, nil
}

// -- Handlers -----------------------------------------------------------------

func (s *LeafLabAPIServer) proposalStore() (setupProposalStore, error) {
	store, ok := s.repo.(setupProposalStore)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "setup change proposals are not available")
	}
	return store, nil
}

// refuseProposalCredential keeps proposal RPCs off-limits to API tokens and
// agent credentials; claim callers are checked separately by their handlers.
func refuseProposalCredential(ctx context.Context, action string) error {
	if claims, ok := grpcauth.ClaimsFromContext(ctx); ok && claims.Issuer == apitoken.Issuer {
		return status.Errorf(codes.PermissionDenied,
			"no API token or agent credential can %s, whatever its owner's roles", action)
	}
	return nil
}

func refuseProposalDecisionCaller(ctx context.Context, action string) error {
	if _, isClaim := claimCallerFromContext(ctx); isClaim {
		return status.Errorf(codes.PermissionDenied, "an agent cannot %s; use LeafLab's pages instead", action)
	}
	return refuseProposalCredential(ctx, action)
}

func (s *LeafLabAPIServer) lockSetupProposal(proposalID int64) func() {
	v, _ := s.setupProposalLocks.LoadOrStore(proposalID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// ProposeSetupChange records a change proposal for the calling user to
// approve on a LeafLab page.
func (s *LeafLabAPIServer) ProposeSetupChange(ctx context.Context, req *pb.ProposeSetupChangeRequest) (*pb.ProposeSetupChangeResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := refuseProposalCredential(ctx, "propose a change"); err != nil {
		return nil, err
	}
	if !s.setupAgentChangesEnabled(ctx) {
		if _, isClaim := claimCallerFromContext(ctx); isClaim {
			logClaimSignal(ctx, "claim_write_refused")
		}
		return nil, status.Error(codes.PermissionDenied, setupAgentChangesDisabledMsg)
	}
	if req == nil || req.GetChange() == nil {
		return nil, status.Error(codes.InvalidArgument, "exactly one change is required")
	}
	change, kind, err := proposalChangeFromRequest(req)
	if err != nil {
		return nil, err
	}
	userID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	allowed, err := s.setupAgentChangesAllowed(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		if _, isClaim := claimCallerFromContext(ctx); isClaim {
			logClaimSignal(ctx, "claim_setup_changes_not_allowed")
		}
		return nil, status.Error(codes.PermissionDenied, setupAgentSettingOffMsg)
	}

	boardID, retireIDs, err := s.validateProposalChange(ctx, kind, change)
	if err != nil {
		return nil, err
	}
	payload, err := protojson.Marshal(change)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode proposal change: %v", err)
	}
	store, err := s.proposalStore()
	if err != nil {
		return nil, err
	}
	proposalID, err := store.CreateSetupChangeProposal(ctx, setupProposal{
		UserID: userID, BoardID: boardID, Kind: kind,
		ChangePayload: payload, RetireSensorIDs: retireIDs,
		State: pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "create setup change proposal: %v", err)
	}
	stored, found, err := store.GetSetupChangeProposal(ctx, proposalID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read setup change proposal: %v", err)
	}
	if !found {
		return nil, status.Errorf(codes.Internal, "setup change proposal %d was not stored", proposalID)
	}
	p, err := s.setupProposalProto(ctx, stored)
	if err != nil {
		return nil, err
	}
	s.logger.Info("setup change proposed",
		"proposal_id", proposalID, "user_id", userID, "board_id", boardID,
		"kind", kind.String(), "retired_sensor_ids", retireIDs)
	return &pb.ProposeSetupChangeResponse{
		Proposal:    p,
		ApprovalUrl: fmt.Sprintf("/help/setup/changes/%d", proposalID),
	}, nil
}

// GetSetupChangeProposal returns one of the calling user's proposals.
func (s *LeafLabAPIServer) GetSetupChangeProposal(ctx context.Context, req *pb.GetSetupChangeProposalRequest) (*pb.GetSetupChangeProposalResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := refuseProposalCredential(ctx, "read a change proposal"); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	userID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.proposalStore()
	if err != nil {
		return nil, err
	}
	p, found, err := store.GetSetupChangeProposal(ctx, req.ProposalId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get setup change proposal: %v", err)
	}
	notFound := status.Errorf(codes.NotFound, "setup change proposal %d not found", req.ProposalId)
	if !found || userID == 0 || p.UserID != userID {
		return nil, notFound
	}
	out, err := s.setupProposalProto(ctx, p)
	if err != nil {
		return nil, err
	}
	return &pb.GetSetupChangeProposalResponse{Proposal: out}, nil
}

// ListSetupChangeProposals returns the calling user's proposals, newest first.
func (s *LeafLabAPIServer) ListSetupChangeProposals(ctx context.Context, req *pb.ListSetupChangeProposalsRequest) (*pb.ListSetupChangeProposalsResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := refuseProposalCredential(ctx, "list change proposals"); err != nil {
		return nil, err
	}
	userID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		req = &pb.ListSetupChangeProposalsRequest{}
	}
	store, err := s.proposalStore()
	if err != nil {
		return nil, err
	}
	if userID == 0 {
		return &pb.ListSetupChangeProposalsResponse{}, nil
	}
	rows, err := store.ListSetupChangeProposals(ctx, userID, req.GetBoardId())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list setup change proposals: %v", err)
	}
	resp := &pb.ListSetupChangeProposalsResponse{}
	for _, p := range rows {
		if p.UserID != userID {
			continue
		}
		out, err := s.setupProposalProto(ctx, p)
		if err != nil {
			return nil, err
		}
		resp.Proposals = append(resp.Proposals, out)
	}
	return resp, nil
}

// ApproveSetupChange applies the stored proposal once, for the proposing user
// only.
func (s *LeafLabAPIServer) ApproveSetupChange(ctx context.Context, req *pb.ApproveSetupChangeRequest) (*pb.ApproveSetupChangeResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := refuseProposalDecisionCaller(ctx, "approve a change proposal"); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	userID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.proposalStore()
	if err != nil {
		return nil, err
	}
	unlock := s.lockSetupProposal(req.ProposalId)
	defer unlock()

	p, found, err := store.GetSetupChangeProposal(ctx, req.ProposalId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get setup change proposal: %v", err)
	}
	notFound := status.Errorf(codes.NotFound, "setup change proposal %d not found", req.ProposalId)
	if !found || p.UserID != userID {
		return nil, notFound
	}
	allowed, err := s.setupAgentChangesAllowed(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		if p.State == pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
			moved, terr := store.TransitionSetupChangeProposal(ctx, p.ProposalID,
				pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, setupAgentSettingOffMsg, nil)
			if terr != nil {
				return nil, status.Errorf(codes.Internal, "record refused setup change proposal: %v", terr)
			}
			if !moved {
				return nil, status.Errorf(codes.FailedPrecondition, "setup change proposal %d was already decided", p.ProposalID)
			}
		}
		return nil, status.Error(codes.PermissionDenied, setupAgentSettingOffMsg)
	}
	if p.State != pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
		return nil, status.Errorf(codes.FailedPrecondition,
			"setup change proposal %d is already %s", p.ProposalID, setupProposalStateText(p.State))
	}
	change, err := decodeProposalChange(p.Kind, p.ChangePayload)
	if err != nil {
		reason := fmt.Sprintf("stored change could not be read: %v", err)
		if moved, terr := store.TransitionSetupChangeProposal(ctx, p.ProposalID,
			pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, reason, nil); terr == nil && moved {
			return nil, status.Error(codes.FailedPrecondition, reason)
		}
		return nil, status.Errorf(codes.Internal, "decode setup change proposal: %v", err)
	}

	if finisher, ok := store.(setupProposalFinalizer); ok {
		moved, err := store.TransitionSetupChangeProposal(ctx, p.ProposalID,
			pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, "", nil)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "claim setup change proposal: %v", err)
		}
		if !moved {
			return nil, status.Errorf(codes.FailedPrecondition, "setup change proposal %d was already decided", p.ProposalID)
		}
		changeID, applyErr := s.applyStoredProposal(ctx, p, change)
		if applyErr != nil {
			reason := proposalRefusalReason(applyErr)
			if ferr := finisher.FinishSetupChangeProposal(ctx, p.ProposalID,
				pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, reason, nil, nil); ferr != nil {
				s.logger.Error("record refused setup change proposal failed", "proposal_id", p.ProposalID, "err", ferr)
			}
			s.logger.Warn("setup change proposal refused on apply",
				"proposal_id", p.ProposalID, "user_id", userID, "board_id", p.BoardID, "reason", reason)
			return nil, applyErr
		}
		now := s.now()
		if ferr := finisher.FinishSetupChangeProposal(ctx, p.ProposalID,
			pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, "", changeID, &now); ferr != nil {
			return nil, status.Errorf(codes.Internal, "record applied setup change proposal: %v", ferr)
		}
		return s.approveResponse(ctx, store, p.ProposalID)
	}

	// Minimal store without a finalizer: serialized by the per-proposal lock,
	// apply then claim the pending transition with the final outcome.
	changeID, applyErr := s.applyStoredProposal(ctx, p, change)
	if applyErr != nil {
		reason := proposalRefusalReason(applyErr)
		moved, terr := store.TransitionSetupChangeProposal(ctx, p.ProposalID,
			pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, reason, nil)
		if terr != nil {
			return nil, status.Errorf(codes.Internal, "record refused setup change proposal: %v", terr)
		}
		if !moved {
			return nil, status.Errorf(codes.FailedPrecondition, "setup change proposal %d was already decided", p.ProposalID)
		}
		s.logger.Warn("setup change proposal refused on apply",
			"proposal_id", p.ProposalID, "user_id", userID, "board_id", p.BoardID, "reason", reason)
		return nil, applyErr
	}
	moved, err := store.TransitionSetupChangeProposal(ctx, p.ProposalID,
		pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, "", changeID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "approve setup change proposal: %v", err)
	}
	if !moved {
		return nil, status.Errorf(codes.FailedPrecondition, "setup change proposal %d was already decided", p.ProposalID)
	}
	return s.approveResponse(ctx, store, p.ProposalID)
}

func (s *LeafLabAPIServer) approveResponse(ctx context.Context, store setupProposalStore, proposalID int64) (*pb.ApproveSetupChangeResponse, error) {
	stored, found, err := store.GetSetupChangeProposal(ctx, proposalID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read approved setup change proposal: %v", err)
	}
	if !found {
		return nil, status.Errorf(codes.Internal, "approved setup change proposal %d disappeared", proposalID)
	}
	out, err := s.setupProposalProto(ctx, stored)
	if err != nil {
		return nil, err
	}
	s.logger.Info("setup change proposal approved",
		"proposal_id", proposalID, "board_id", stored.BoardID, "kind", stored.Kind.String(),
		"change_id", stored.ResultingChangeID)
	return &pb.ApproveSetupChangeResponse{Proposal: out}, nil
}

// DeclineSetupChange marks the stored proposal declined, for the proposing
// user only.
func (s *LeafLabAPIServer) DeclineSetupChange(ctx context.Context, req *pb.DeclineSetupChangeRequest) (*pb.DeclineSetupChangeResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := refuseProposalDecisionCaller(ctx, "decline a change proposal"); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	userID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.proposalStore()
	if err != nil {
		return nil, err
	}
	unlock := s.lockSetupProposal(req.ProposalId)
	defer unlock()

	p, found, err := store.GetSetupChangeProposal(ctx, req.ProposalId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get setup change proposal: %v", err)
	}
	notFound := status.Errorf(codes.NotFound, "setup change proposal %d not found", req.ProposalId)
	if !found || p.UserID != userID {
		return nil, notFound
	}
	moved, err := store.TransitionSetupChangeProposal(ctx, p.ProposalID,
		pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED, "", nil)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "decline setup change proposal: %v", err)
	}
	if !moved {
		return nil, status.Errorf(codes.FailedPrecondition, "setup change proposal %d was already decided", p.ProposalID)
	}
	stored, found, err := store.GetSetupChangeProposal(ctx, p.ProposalID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read declined setup change proposal: %v", err)
	}
	if !found {
		return nil, status.Errorf(codes.Internal, "declined setup change proposal %d disappeared", p.ProposalID)
	}
	out, err := s.setupProposalProto(ctx, stored)
	if err != nil {
		return nil, err
	}
	s.logger.Info("setup change proposal declined", "proposal_id", p.ProposalID, "user_id", userID)
	return &pb.DeclineSetupChangeResponse{Proposal: out}, nil
}

// -- Proposal validation and application --------------------------------------

func proposalChangeFromRequest(req *pb.ProposeSetupChangeRequest) (proto.Message, pb.SetupChangeProposalKind, error) {
	switch c := req.GetChange().(type) {
	case *pb.ProposeSetupChangeRequest_RenameBoard:
		if c.RenameBoard != nil {
			return c.RenameBoard, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD, nil
		}
	case *pb.ProposeSetupChangeRequest_RenameSensor:
		if c.RenameSensor != nil {
			return c.RenameSensor, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_SENSOR, nil
		}
	case *pb.ProposeSetupChangeRequest_SetBoardLocation:
		if c.SetBoardLocation != nil {
			return c.SetBoardLocation, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_SET_BOARD_LOCATION, nil
		}
	case *pb.ProposeSetupChangeRequest_PlaceSensor:
		if c.PlaceSensor != nil {
			return c.PlaceSensor, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_PLACE_SENSOR, nil
		}
	case *pb.ProposeSetupChangeRequest_AddSensorChip:
		if c.AddSensorChip != nil {
			return c.AddSensorChip, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP, nil
		}
	case *pb.ProposeSetupChangeRequest_RewireChip:
		if c.RewireChip != nil {
			return c.RewireChip, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_REWIRE_CHIP, nil
		}
	case *pb.ProposeSetupChangeRequest_RetireSensor:
		if c.RetireSensor != nil {
			return c.RetireSensor, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR, nil
		}
	}
	return nil, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_UNSPECIFIED,
		status.Error(codes.InvalidArgument, "exactly one change is required")
}

func decodeProposalChange(kind pb.SetupChangeProposalKind, payload []byte) (proto.Message, error) {
	var msg proto.Message
	switch kind {
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD:
		msg = &pb.RenameBoardRequest{}
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_SENSOR:
		msg = &pb.RenameSensorRequest{}
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_SET_BOARD_LOCATION:
		msg = &pb.SetBoardRegionRequest{}
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_PLACE_SENSOR:
		msg = &pb.PlaceSensorRequest{}
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP:
		msg = &pb.AddSensorChipRequest{}
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_REWIRE_CHIP:
		msg = &pb.RewireChipRequest{}
	case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR:
		msg = &pb.RetireSensorRequest{}
	default:
		return nil, fmt.Errorf("unknown proposal kind %v", kind)
	}
	if err := protojson.Unmarshal(payload, msg); err != nil {
		return nil, err
	}
	return msg, nil
}

func (s *LeafLabAPIServer) validateProposalChange(ctx context.Context, kind pb.SetupChangeProposalKind, change proto.Message) (int64, []int64, error) {
	switch c := change.(type) {
	case *pb.RenameBoardRequest:
		if _, err := s.repo.GetBoardIdentity(ctx, c.BoardId); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, nil, status.Errorf(codes.NotFound, "board %d not found", c.BoardId)
			}
			return 0, nil, status.Errorf(codes.Internal, "get board identity: %v", err)
		}
		if _, err := s.authorizeBoardWrite(ctx, c.BoardId); err != nil {
			return 0, nil, err
		}
		if strings.TrimSpace(c.Name) == "" {
			return 0, nil, status.Error(codes.InvalidArgument, "name must not be empty")
		}
		return c.BoardId, nil, nil

	case *pb.RenameSensorRequest:
		if strings.TrimSpace(c.Name) == "" {
			return 0, nil, status.Error(codes.InvalidArgument, "name must not be empty")
		}
		boardID, ok, err := s.repo.GetBoardIDForSensor(ctx, c.SensorId)
		if err != nil {
			return 0, nil, status.Errorf(codes.Internal, "get board for sensor: %v", err)
		}
		if !ok {
			return 0, nil, status.Errorf(codes.NotFound, "sensor %d not found", c.SensorId)
		}
		if err := s.authorizeSensorChange(ctx, boardID); err != nil {
			return 0, nil, err
		}
		_, in, err := s.boardComposeInput(ctx, boardID)
		if err != nil {
			return 0, nil, err
		}
		consent, err := validateWithRetireConsent(in, renameSubmission(c))
		if err != nil {
			return 0, nil, err
		}
		return boardID, consent.RetireIDs(), nil

	case *pb.SetBoardRegionRequest:
		if _, err := s.repo.GetBoardIdentity(ctx, c.BoardId); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, nil, status.Errorf(codes.NotFound, "board %d not found", c.BoardId)
			}
			return 0, nil, status.Errorf(codes.Internal, "get board identity: %v", err)
		}
		callerUserID, err := s.authorizeBoardWrite(ctx, c.BoardId)
		if err != nil {
			return 0, nil, err
		}
		if c.RegionId != nil {
			if err := s.authorizeBoardPlacementRegion(ctx, callerUserID, c.BoardId, *c.RegionId); err != nil {
				return 0, nil, err
			}
		}
		currentRegionID, _, err := s.repo.GetCurrentBoardRegion(ctx, c.BoardId)
		if err != nil {
			return 0, nil, status.Errorf(codes.Internal, "get current recorded region: %v", err)
		}
		if err := s.refuseHiddenMemberPlacement(ctx, callerUserID, c.BoardId, currentRegionID,
			"change the board's location while it is in a location not shared with the household"); err != nil {
			return 0, nil, err
		}
		if c.RegionId == nil && currentRegionID == nil {
			return 0, nil, status.Errorf(codes.FailedPrecondition, "board %d has no recorded region", c.BoardId)
		}
		if c.RegionId != nil && currentRegionID != nil && *c.RegionId == *currentRegionID {
			return 0, nil, status.Errorf(codes.FailedPrecondition,
				"board %d is already recorded in region %d", c.BoardId, *c.RegionId)
		}
		return c.BoardId, nil, nil

	case *pb.PlaceSensorRequest:
		if c.RegionId <= 0 {
			return 0, nil, status.Error(codes.InvalidArgument, "region_id must identify an existing region")
		}
		boardID, ok, err := s.repo.GetBoardIDForSensor(ctx, c.SensorId)
		if err != nil {
			return 0, nil, status.Errorf(codes.Internal, "get board for sensor: %v", err)
		}
		if !ok {
			return 0, nil, status.Errorf(codes.NotFound, "sensor %d not found", c.SensorId)
		}
		callerUserID, err := s.authorizeBoardWrite(ctx, boardID)
		if err != nil {
			return 0, nil, err
		}
		if err := s.authorizeBoardPlacementRegion(ctx, callerUserID, boardID, c.RegionId); err != nil {
			return 0, nil, err
		}
		_, currentRegionID, err := s.sensorPlacement(ctx, boardID, c.SensorId)
		if err != nil {
			return 0, nil, err
		}
		if err := s.refuseHiddenMemberPlacement(ctx, callerUserID, boardID, currentRegionID,
			"move a sensor placed in a location not shared with the household"); err != nil {
			return 0, nil, err
		}
		return boardID, nil, nil

	case *pb.AddSensorChipRequest:
		if err := s.authorizeSensorChange(ctx, c.BoardId); err != nil {
			return 0, nil, err
		}
		validationReq := proto.Clone(c).(*pb.AddSensorChipRequest)
		for _, sensor := range validationReq.Sensors {
			sensor.Name = strings.TrimSpace(sensor.GetName())
		}
		sub, err := addChipSubmission(validationReq)
		if err != nil {
			return 0, nil, err
		}
		_, in, err := s.boardComposeInput(ctx, c.BoardId)
		if err != nil {
			return 0, nil, err
		}
		consent, err := validateWithRetireConsent(in, sub)
		if err != nil {
			return 0, nil, err
		}
		if _, err := s.addableChip(ctx, validationReq); err != nil {
			return 0, nil, err
		}
		return c.BoardId, consent.RetireIDs(), nil

	case *pb.RewireChipRequest:
		boardID, ok, err := s.repo.GetBoardIDForSensor(ctx, c.SensorId)
		if err != nil {
			return 0, nil, status.Errorf(codes.Internal, "get board for sensor: %v", err)
		}
		if !ok {
			return 0, nil, status.Errorf(codes.NotFound, "sensor %d not found", c.SensorId)
		}
		if err := s.authorizeSensorChange(ctx, boardID); err != nil {
			return 0, nil, err
		}
		_, in, err := s.boardComposeInput(ctx, boardID)
		if err != nil {
			return 0, nil, err
		}
		sub, err := rewireSubmission(in, c)
		if err != nil {
			return 0, nil, err
		}
		sensors, target, err := chipSensors(in, c.SensorId)
		if err != nil {
			return 0, nil, err
		}
		replaced := replacedAdds(in, sensors)
		consent, err := validateWithRetireConsent(withoutChanges(in, replaced), sub)
		if err != nil {
			return 0, nil, err
		}
		if _, err := s.chipName(ctx, target.GetChipType()); err != nil {
			return 0, nil, err
		}
		return boardID, consent.RetireIDs(), nil

	case *pb.RetireSensorRequest:
		boardID, ok, err := s.repo.GetBoardIDForSensor(ctx, c.SensorId)
		if err != nil {
			return 0, nil, status.Errorf(codes.Internal, "get board for sensor: %v", err)
		}
		if !ok {
			return 0, nil, status.Errorf(codes.NotFound, "sensor %d not found", c.SensorId)
		}
		if err := s.authorizeSensorChange(ctx, boardID); err != nil {
			return 0, nil, err
		}
		return boardID, []int64{c.SensorId}, nil
	}
	return 0, nil, status.Errorf(codes.InvalidArgument, "unsupported proposal change %v", kind)
}

// validateWithRetireConsent resolves every quiet sensor the change would
// retire, adding each needed consent until validation succeeds or a
// non-retirement refusal stops it.
func validateWithRetireConsent(in configcompose.ComposeInput, sub configcompose.Submission) (configcompose.Consent, error) {
	for range 16 {
		consent, err := ValidateSensorChange(in, sub)
		if err == nil {
			return consent, nil
		}
		added := false
		for _, id := range retireConsentIDs(err) {
			if !slices.Contains(sub.Consented, id) {
				sub.Consented = append(sub.Consented, id)
				added = true
			}
		}
		if !added {
			return consent, err
		}
	}
	return ValidateSensorChange(in, sub)
}

func retireConsentIDs(err error) []int64 {
	var ids []int64
	for _, detail := range status.Convert(err).Details() {
		required, ok := detail.(*pb.RetireConsentRequired)
		if !ok {
			continue
		}
		for _, sensor := range required.GetSensors() {
			if sensor.GetSensorId() != 0 {
				ids = append(ids, sensor.GetSensorId())
			}
		}
	}
	return ids
}

func (s *LeafLabAPIServer) applyStoredProposal(ctx context.Context, p setupProposal, change proto.Message) (*int64, error) {
	switch c := change.(type) {
	case *pb.RenameBoardRequest:
		if c.BoardId != 0 && p.BoardID != 0 && c.BoardId != p.BoardID {
			return nil, status.Errorf(codes.FailedPrecondition, "stored change is not for board %d", p.BoardID)
		}
		_, err := s.RenameBoard(ctx, c)
		return nil, err
	case *pb.RenameSensorRequest:
		c.RetireSensorIds = slices.Clone(p.RetireSensorIDs)
		_, err := s.RenameSensor(ctx, c)
		return nil, err
	case *pb.SetBoardRegionRequest:
		if c.BoardId != 0 && p.BoardID != 0 && c.BoardId != p.BoardID {
			return nil, status.Errorf(codes.FailedPrecondition, "stored change is not for board %d", p.BoardID)
		}
		_, err := s.SetBoardRegion(ctx, c)
		return nil, err
	case *pb.PlaceSensorRequest:
		_, err := s.PlaceSensor(ctx, c)
		return nil, err
	case *pb.AddSensorChipRequest:
		if c.BoardId != 0 && p.BoardID != 0 && c.BoardId != p.BoardID {
			return nil, status.Errorf(codes.FailedPrecondition, "stored change is not for board %d", p.BoardID)
		}
		c.RetireSensorIds = slices.Clone(p.RetireSensorIDs)
		resp, err := s.AddSensorChip(ctx, c)
		if err != nil {
			return nil, err
		}
		id := resp.GetChangeId()
		return &id, nil
	case *pb.RewireChipRequest:
		c.RetireSensorIds = slices.Clone(p.RetireSensorIDs)
		resp, err := s.RewireChip(ctx, c)
		if err != nil {
			return nil, err
		}
		id := resp.GetChangeId()
		return &id, nil
	case *pb.RetireSensorRequest:
		if !slices.Contains(p.RetireSensorIDs, c.SensorId) {
			return nil, status.Errorf(codes.FailedPrecondition,
				"proposal %d does not list sensor %d to retire", p.ProposalID, c.SensorId)
		}
		_, err := s.RetireSensor(ctx, c)
		return nil, err
	default:
		return nil, status.Errorf(codes.Internal, "proposal %d has unsupported change", p.ProposalID)
	}
}

func proposalRefusalReason(err error) string {
	if st, ok := status.FromError(err); ok && st.Message() != "" {
		return st.Message()
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// -- Proto projection ---------------------------------------------------------

func (s *LeafLabAPIServer) setupProposalProto(ctx context.Context, p setupProposal) (*pb.SetupChangeProposal, error) {
	change, err := decodeProposalChange(p.Kind, p.ChangePayload)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "decode setup change proposal %d: %v", p.ProposalID, err)
	}
	out := &pb.SetupChangeProposal{
		ProposalId: p.ProposalID,
		Kind:       p.Kind,
		BoardId:    p.BoardID,
		State:      p.State,
	}
	switch c := change.(type) {
	case *pb.RenameBoardRequest:
		out.Change = &pb.SetupChangeProposal_RenameBoard{RenameBoard: c}
	case *pb.RenameSensorRequest:
		out.Change = &pb.SetupChangeProposal_RenameSensor{RenameSensor: c}
	case *pb.SetBoardRegionRequest:
		out.Change = &pb.SetupChangeProposal_SetBoardLocation{SetBoardLocation: c}
	case *pb.PlaceSensorRequest:
		out.Change = &pb.SetupChangeProposal_PlaceSensor{PlaceSensor: c}
	case *pb.AddSensorChipRequest:
		out.Change = &pb.SetupChangeProposal_AddSensorChip{AddSensorChip: c}
	case *pb.RewireChipRequest:
		out.Change = &pb.SetupChangeProposal_RewireChip{RewireChip: c}
	case *pb.RetireSensorRequest:
		out.Change = &pb.SetupChangeProposal_RetireSensor{RetireSensor: c}
	}
	out.RetiredSensors = s.retiredSensorsForProposal(ctx, p, change)
	if !p.CreatedAt.IsZero() {
		out.CreatedAt = timestamppb.New(p.CreatedAt)
	}
	if p.DecidedAt != nil {
		out.DecidedAt = timestamppb.New(*p.DecidedAt)
	}
	if p.AppliedAt != nil {
		out.AppliedAt = timestamppb.New(*p.AppliedAt)
	}
	if p.ResultingChangeID != nil {
		out.ChangeId = *p.ResultingChangeID
	}
	outcome, reason := s.setupProposalOutcome(ctx, p)
	out.Outcome = outcome
	if p.State == pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED {
		out.RefusalReason = p.Result
	}
	if outcome == pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_REFUSED && reason != "" {
		out.RefusalReason = reason
	}
	return out, nil
}

func (s *LeafLabAPIServer) retiredSensorsForProposal(ctx context.Context, p setupProposal, change proto.Message) []*pb.SensorToRetire {
	if len(p.RetireSensorIDs) == 0 {
		return nil
	}
	names := map[int64]string{}
	if inventory, err := s.repo.ListSensorInventoryForBoard(ctx, p.BoardID); err == nil {
		for _, sensor := range inventory {
			names[sensor.SensorID] = sensor.Name
		}
	}
	if len(names) == 0 {
		if details, err := s.repo.ListSensorDetailsForBoard(ctx, p.BoardID); err == nil {
			for _, sensor := range details {
				names[sensor.SensorID] = sensor.SensorName
			}
		}
	}
	needs := s.proposalRetireNeeds(ctx, p, change)
	out := make([]*pb.SensorToRetire, 0, len(p.RetireSensorIDs))
	for _, id := range p.RetireSensorIDs {
		out = append(out, &pb.SensorToRetire{SensorId: id, Name: names[id], Need: needs[id]})
	}
	return out
}

func (s *LeafLabAPIServer) proposalRetireNeeds(ctx context.Context, p setupProposal, change proto.Message) map[int64]string {
	var in configcompose.ComposeInput
	var sub configcompose.Submission
	var err error
	switch c := change.(type) {
	case *pb.RenameSensorRequest:
		if _, in, err = s.boardComposeInput(ctx, p.BoardID); err != nil {
			return nil
		}
		sub = renameSubmission(c)
	case *pb.AddSensorChipRequest:
		validationReq := proto.Clone(c).(*pb.AddSensorChipRequest)
		for _, sensor := range validationReq.Sensors {
			sensor.Name = strings.TrimSpace(sensor.GetName())
		}
		if sub, err = addChipSubmission(validationReq); err != nil {
			return nil
		}
		if _, in, err = s.boardComposeInput(ctx, p.BoardID); err != nil {
			return nil
		}
	case *pb.RewireChipRequest:
		if _, in, err = s.boardComposeInput(ctx, p.BoardID); err != nil {
			return nil
		}
		if sub, err = rewireSubmission(in, c); err != nil {
			return nil
		}
		sensors, _, err := chipSensors(in, c.SensorId)
		if err != nil {
			return nil
		}
		in = withoutChanges(in, replacedAdds(in, sensors))
	default:
		return nil
	}
	sub.Consented = nil
	_, err = ValidateSensorChange(in, sub)
	if err == nil {
		return nil
	}
	needs := map[int64]string{}
	for _, detail := range status.Convert(err).Details() {
		required, ok := detail.(*pb.RetireConsentRequired)
		if !ok {
			continue
		}
		for _, sensor := range required.GetSensors() {
			needs[sensor.GetSensorId()] = sensor.GetNeed()
		}
	}
	return needs
}

func (s *LeafLabAPIServer) setupProposalOutcome(ctx context.Context, p setupProposal) (pb.SetupChangeOutcome, string) {
	switch p.State {
	case pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED:
		return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_REFUSED, p.Result
	case pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED:
		switch p.Kind {
		case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP,
			pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_REWIRE_CHIP:
			if p.ResultingChangeID == nil {
				return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD, ""
			}
			rec, found, err := s.repo.GetSensorChange(ctx, *p.ResultingChangeID)
			if err != nil || !found {
				return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD, ""
			}
			switch rec.Status() {
			case sensorchange.StatusWaiting:
				return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD, ""
			case sensorchange.StatusRejected:
				reason := rec.AnswerReason
				if reason == "" {
					reason = "the board rejected the change"
				}
				return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_REFUSED, reason
			default:
				return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, ""
			}
		case pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR:
			if st, ok := s.repo.(setupProposalConfigStateStore); ok {
				accepted, exists, err := st.LatestDeviceConfigAccepted(ctx, p.BoardID)
				if err == nil && exists && !accepted {
					return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD, ""
				}
			}
			return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, ""
		default:
			return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, ""
		}
	default:
		return pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_UNSPECIFIED, ""
	}
}
