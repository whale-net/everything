package main

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/secretscheck"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/whagent"
)

// setupProposalFakeRepo is the in-memory proposal store behind the unit tests.
// Its TransitionSetupChangeProposal is atomic under mu, mirroring the SQL
// `UPDATE ... WHERE state = 'pending'` that guarantees one decision.
type setupProposalFakeRepo struct {
	*setupAgentSettingsFakeRepo

	mu                sync.Mutex
	proposals         map[int64]setupProposal
	nextProposalID    int64
	transitions       int
	renameCalls       int
	retireCalls       int
	sensorChangeByID  map[int64]sensorchange.Record
	latestConfigState map[int64]bool
}

func newSetupProposalFakeRepo() *setupProposalFakeRepo {
	return &setupProposalFakeRepo{
		setupAgentSettingsFakeRepo: newSetupAgentSettingsFakeRepo(),
		proposals:                  map[int64]setupProposal{},
		sensorChangeByID:           map[int64]sensorchange.Record{},
		latestConfigState:          map[int64]bool{},
	}
}

func (r *setupProposalFakeRepo) CreateSetupChangeProposal(_ context.Context, p setupProposal) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextProposalID++
	p.ProposalID = r.nextProposalID
	p.CreatedAt = time.Now()
	r.proposals[p.ProposalID] = p
	return p.ProposalID, nil
}

func (r *setupProposalFakeRepo) GetSetupChangeProposal(_ context.Context, id int64) (setupProposal, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.proposals[id]
	return p, ok, nil
}

func (r *setupProposalFakeRepo) ListSetupChangeProposals(_ context.Context, userID, boardID int64) ([]setupProposal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []setupProposal
	for id := int64(1); id <= r.nextProposalID; id++ {
		p, ok := r.proposals[id]
		if !ok || p.UserID != userID || (boardID != 0 && p.BoardID != boardID) {
			continue
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b setupProposal) int {
		if a.CreatedAt.After(b.CreatedAt) {
			return -1
		}
		if a.CreatedAt.Before(b.CreatedAt) {
			return 1
		}
		if a.ProposalID > b.ProposalID {
			return -1
		}
		return 1
	})
	return out, nil
}

func (r *setupProposalFakeRepo) TransitionSetupChangeProposal(_ context.Context, id int64, to pb.SetupChangeProposalState, result string, changeID *int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.transitions++
	p, ok := r.proposals[id]
	if !ok || p.State != pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
		return false, nil
	}
	now := time.Now()
	p.State = to
	p.Result = result
	p.ResultingChangeID = changeID
	p.DecidedAt = &now
	if to == pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED {
		p.AppliedAt = &now
	}
	r.proposals[id] = p
	return true, nil
}

func (r *setupProposalFakeRepo) FinishSetupChangeProposal(_ context.Context, id int64, st pb.SetupChangeProposalState, result string, changeID *int64, appliedAt *time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.proposals[id]
	if !ok {
		return nil
	}
	p.State = st
	p.Result = result
	p.ResultingChangeID = changeID
	p.AppliedAt = appliedAt
	r.proposals[id] = p
	return nil
}

func (r *setupProposalFakeRepo) RenameBoard(ctx context.Context, boardID int64, name string) error {
	r.mu.Lock()
	r.renameCalls++
	r.mu.Unlock()
	return r.setupAgentSettingsFakeRepo.fakeRepository.RenameBoard(ctx, boardID, name)
}

func (r *setupProposalFakeRepo) RetireSensor(ctx context.Context, sensorID, userID int64, config []byte) (int64, error) {
	r.mu.Lock()
	r.retireCalls++
	r.mu.Unlock()
	return r.setupAgentSettingsFakeRepo.fakeRepository.RetireSensor(ctx, sensorID, userID, config)
}

func (r *setupProposalFakeRepo) GetSensorChange(_ context.Context, id int64) (sensorchange.Record, bool, error) {
	rec, ok := r.sensorChangeByID[id]
	return rec, ok, nil
}

func (r *setupProposalFakeRepo) LatestDeviceConfigAccepted(_ context.Context, boardID int64) (accepted, exists bool, err error) {
	accepted, exists = r.latestConfigState[boardID]
	return accepted, exists, nil
}

func (r *setupProposalFakeRepo) put(p setupProposal) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextProposalID++
	p.ProposalID = r.nextProposalID
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now()
	}
	r.proposals[p.ProposalID] = p
	return p.ProposalID
}

func (r *setupProposalFakeRepo) proposal(id int64) setupProposal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.proposals[id]
}

// newSetupProposalsServer builds a server whose issue-10 board is owned by
// Alice (user 1) and issue-20 board by Bob (user 2).
func newSetupProposalsServer(t *testing.T) (*LeafLabAPIServer, *setupProposalFakeRepo) {
	t.Helper()
	repo := newSetupProposalFakeRepo()
	repo.users["prop-alice"] = 1
	repo.users["prop-bob"] = 2
	repo.users["prop-admin"] = 3
	repo.admins[3] = true
	repo.owners[10] = 1
	repo.owners[20] = 2
	repo.boardIdentity[10] = BoardIdentity{DeviceID: "dev-10"}
	repo.boardIdentity[20] = BoardIdentity{DeviceID: "dev-20"}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	return srv, repo
}

func setupProposalsOIDC(subject string, roles ...string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  "https://keycloak.test/realms/leaflab",
		Subject: subject,
		Roles:   roles,
	})
}

func setupProposalsClaimCtx(subject string, flagOn bool) context.Context {
	ctx := withClaimCaller(setupProposalsOIDC(subject), &whagent.Claim{})
	return context.WithValue(ctx, setupAgentChangesFlagKey{}, flagOn)
}

func setupProposalsCredentialCtx(subject string, roles ...string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  apitoken.Issuer,
		Subject: subject,
		Roles:   roles,
	})
}

func renameBoardProposal(boardID int64, name string) *pb.ProposeSetupChangeRequest {
	return &pb.ProposeSetupChangeRequest{Change: &pb.ProposeSetupChangeRequest_RenameBoard{
		RenameBoard: &pb.RenameBoardRequest{BoardId: boardID, Name: name},
	}}
}

func TestSetupProposals_FlagOffRefusesProposeEvenForOwner(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "")
	capture := secretscheck.Install(t)
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true

	_, err := srv.ProposeSetupChange(setupProposalsOIDC("prop-alice"), renameBoardProposal(10, "Greenhouse"))
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "read-only")

	claimCtx := setupProposalsClaimCtx("prop-alice", false)
	logsBefore := capture.Logs()
	_, err = srv.ProposeSetupChange(claimCtx, renameBoardProposal(10, "Greenhouse"))
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, strings.TrimPrefix(capture.Logs(), logsBefore), "claim_write_refused",
		"a flag-off refusal must emit the operator signal")
	assert.Empty(t, repo.proposals)
	assert.Zero(t, repo.renameCalls)
}

func TestSetupProposals_ClaimCallerProposesAndReadsOnlyOwnProposals(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true
	repo.settings[2] = true

	aliceClaim := setupProposalsClaimCtx("prop-alice", true)
	bobClaim := setupProposalsClaimCtx("prop-bob", true)

	proposed, err := srv.ProposeSetupChange(aliceClaim, renameBoardProposal(10, "Greenhouse"))
	require.NoError(t, err)
	aliceProposal := proposed.GetProposal()
	require.NotNil(t, aliceProposal)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING, aliceProposal.GetState())
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_UNSPECIFIED, aliceProposal.GetOutcome())
	assert.Equal(t, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD, aliceProposal.GetKind())
	assert.Equal(t, "Greenhouse", aliceProposal.GetRenameBoard().GetName())
	assert.Contains(t, proposed.GetApprovalUrl(), "/help/setup/changes/")
	assert.EqualValues(t, 10, aliceProposal.GetBoardId())

	// A claim caller cannot propose a change to a board they do not own.
	_, err = srv.ProposeSetupChange(aliceClaim, renameBoardProposal(20, "Hijack"))
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	bobProposed, err := srv.ProposeSetupChange(bobClaim, renameBoardProposal(20, "Bob's"))
	require.NoError(t, err)
	bobProposalID := bobProposed.GetProposal().GetProposalId()

	// Each user reads only their own proposals.
	got, err := srv.GetSetupChangeProposal(aliceClaim, &pb.GetSetupChangeProposalRequest{ProposalId: aliceProposal.GetProposalId()})
	require.NoError(t, err)
	assert.EqualValues(t, aliceProposal.GetProposalId(), got.GetProposal().GetProposalId())

	_, err = srv.GetSetupChangeProposal(aliceClaim, &pb.GetSetupChangeProposalRequest{ProposalId: bobProposalID})
	assert.Equal(t, codes.NotFound, status.Code(err))

	listed, err := srv.ListSetupChangeProposals(aliceClaim, &pb.ListSetupChangeProposalsRequest{})
	require.NoError(t, err)
	require.Len(t, listed.GetProposals(), 1)
	assert.EqualValues(t, aliceProposal.GetProposalId(), listed.GetProposals()[0].GetProposalId())

	// API tokens and agent credentials cannot propose or read.
	for _, ctx := range []context.Context{
		setupProposalsCredentialCtx("prop-alice"),
		setupProposalsCredentialCtx("prop-alice", adminRole),
	} {
		_, err = srv.ProposeSetupChange(ctx, renameBoardProposal(10, "Token"))
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		_, err = srv.GetSetupChangeProposal(ctx, &pb.GetSetupChangeProposalRequest{ProposalId: aliceProposal.GetProposalId()})
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		_, err = srv.ListSetupChangeProposals(ctx, &pb.ListSetupChangeProposalsRequest{})
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	}
	assert.Zero(t, repo.renameCalls, "proposing must not apply the change")
}

func TestSetupProposals_SettingOffRefusesProposeAndSaysWhereToAllow(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	capture := secretscheck.Install(t)
	srv, repo := newSetupProposalsServer(t)

	claimCtx := setupProposalsClaimCtx("prop-alice", true)
	logsBefore := capture.Logs()
	_, err := srv.ProposeSetupChange(claimCtx, renameBoardProposal(10, "Greenhouse"))
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	msg := status.Convert(err).Message()
	assert.Contains(t, msg, "/settings", "the refusal must say where to allow it")
	assert.Contains(t, msg, "Allow the setup agent")
	assert.Contains(t, strings.TrimPrefix(capture.Logs(), logsBefore), "claim_setup_changes_not_allowed")
	assert.Empty(t, repo.proposals, "a refused propose must not record a proposal")
}

func TestSetupProposals_SettingOffAtApproveRefusesAndRecordsRefused(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true

	proposed, err := srv.ProposeSetupChange(setupProposalsClaimCtx("prop-alice", true), renameBoardProposal(10, "Greenhouse"))
	require.NoError(t, err)
	id := proposed.GetProposal().GetProposalId()

	repo.settings[1] = false
	_, err = srv.ApproveSetupChange(setupProposalsOIDC("prop-alice"), &pb.ApproveSetupChangeRequest{ProposalId: id})
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "/settings")
	stored := repo.proposal(id)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, stored.State)
	assert.Contains(t, stored.Result, "/settings")
	assert.Zero(t, repo.renameCalls, "setting off must refuse before applying")
}

func TestSetupProposals_ApproveAndDeclineOnlyProposingWebUIUser(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true

	proposed, err := srv.ProposeSetupChange(setupProposalsClaimCtx("prop-alice", true), renameBoardProposal(10, "Greenhouse"))
	require.NoError(t, err)
	id := proposed.GetProposal().GetProposalId()

	refused := map[string]context.Context{
		"claim caller":              setupProposalsClaimCtx("prop-alice", true),
		"API token":                 setupProposalsCredentialCtx("prop-alice"),
		"agent credential with admin": setupProposalsCredentialCtx("prop-alice", adminRole),
		"another user":              setupProposalsOIDC("prop-bob"),
		"admin other than proposer": setupProposalsOIDC("prop-admin", adminRole),
	}
	for name, ctx := range refused {
		t.Run("approve refused to "+name, func(t *testing.T) {
			_, err := srv.ApproveSetupChange(ctx, &pb.ApproveSetupChangeRequest{ProposalId: id})
			require.Error(t, err)
			if name == "another user" || name == "admin other than proposer" {
				assert.Equal(t, codes.NotFound, status.Code(err))
			} else {
				assert.Equal(t, codes.PermissionDenied, status.Code(err))
			}
		})
		t.Run("decline refused to "+name, func(t *testing.T) {
			_, err := srv.DeclineSetupChange(ctx, &pb.DeclineSetupChangeRequest{ProposalId: id})
			require.Error(t, err)
			if name == "another user" || name == "admin other than proposer" {
				assert.Equal(t, codes.NotFound, status.Code(err))
			} else {
				assert.Equal(t, codes.PermissionDenied, status.Code(err))
			}
		})
	}
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING, repo.proposal(id).State,
		"a refused decision must leave the proposal pending")
	assert.Zero(t, repo.renameCalls)

	declined, err := srv.DeclineSetupChange(setupProposalsOIDC("prop-alice"), &pb.DeclineSetupChangeRequest{ProposalId: id})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED, declined.GetProposal().GetState())
	assert.Zero(t, repo.renameCalls, "declining must not apply the change")

	// A declined proposal can no longer be approved.
	_, err = srv.ApproveSetupChange(setupProposalsOIDC("prop-alice"), &pb.ApproveSetupChangeRequest{ProposalId: id})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestSetupProposals_OneApprovalAppliesExactlyOnceUnderConcurrentApproves(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true

	proposed, err := srv.ProposeSetupChange(setupProposalsClaimCtx("prop-alice", true), renameBoardProposal(10, "Greenhouse"))
	require.NoError(t, err)
	id := proposed.GetProposal().GetProposalId()

	const attempts = 8
	var wg sync.WaitGroup
	results := make([]error, attempts)
	for i := range attempts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = srv.ApproveSetupChange(setupProposalsOIDC("prop-alice"), &pb.ApproveSetupChangeRequest{ProposalId: id})
		}(i)
	}
	wg.Wait()

	successes := 0
	for _, err := range results {
		if err == nil {
			successes++
			continue
		}
		assert.Equal(t, codes.FailedPrecondition, status.Code(err), "only the first approve may apply; got %v", err)
	}
	assert.Equal(t, 1, successes, "exactly one approval must succeed")
	assert.Equal(t, 1, repo.renameCalls, "the stored change must be applied exactly once")
	assert.Len(t, repo.renamedBoards, 1)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, repo.proposal(id).State)
}

func TestSetupProposals_AppliedChangeIsExactlyTheStoredOne(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true

	proposed, err := srv.ProposeSetupChange(setupProposalsClaimCtx("prop-alice", true), renameBoardProposal(10, "Original"))
	require.NoError(t, err)
	id := proposed.GetProposal().GetProposalId()

	// The stored payload is frozen at creation; nothing on approve names a change.
	approveDescriptor := (&pb.ApproveSetupChangeRequest{}).ProtoReflect().Descriptor()
	assert.Equal(t, 1, approveDescriptor.Fields().Len(), "an approval must carry only the proposal id")
	declineDescriptor := (&pb.DeclineSetupChangeRequest{}).ProtoReflect().Descriptor()
	assert.Equal(t, 1, declineDescriptor.Fields().Len(), "a decline must carry only the proposal id")

	stored := repo.proposal(id)
	var frozen pb.RenameBoardRequest
	require.NoError(t, protojson.Unmarshal(stored.ChangePayload, &frozen))
	assert.Equal(t, "Original", frozen.GetName())

	approved, err := srv.ApproveSetupChange(setupProposalsOIDC("prop-alice"), &pb.ApproveSetupChangeRequest{ProposalId: id})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, approved.GetProposal().GetOutcome())
	assert.NotNil(t, approved.GetProposal().GetAppliedAt())
	assert.NotNil(t, approved.GetProposal().GetDecidedAt())
	require.Len(t, repo.renamedBoards, 1)
	assert.Equal(t, "Original", repo.renamedBoards[0].name)

	// A second approval cannot re-apply or edit the decided proposal.
	_, err = srv.ApproveSetupChange(setupProposalsOIDC("prop-alice"), &pb.ApproveSetupChangeRequest{ProposalId: id})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, 1, repo.renameCalls)
}

func TestSetupProposals_PreviewListsRetiredSensorsAndApplyRetiresOnlyListed(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true

	repo.inventory[10] = []configcompose.InventorySensor{
		{SensorID: 7, Name: "back-left"},
		{SensorID: 8, Name: "back-right"},
	}
	retirePayload, err := protojson.Marshal(&pb.RetireSensorRequest{SensorId: 7})
	require.NoError(t, err)

	previewID := repo.put(setupProposal{
		UserID: 1, BoardID: 10,
		Kind:            pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR,
		ChangePayload:   retirePayload,
		RetireSensorIDs: []int64{7, 8},
		State:           pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	})
	preview, err := srv.GetSetupChangeProposal(setupProposalsOIDC("prop-alice"), &pb.GetSetupChangeProposalRequest{ProposalId: previewID})
	require.NoError(t, err)
	retired := preview.GetProposal().GetRetiredSensors()
	require.Len(t, retired, 2, "the preview must list every sensor the change would retire")
	assert.EqualValues(t, 7, retired[0].GetSensorId())
	assert.Equal(t, "back-left", retired[0].GetName())
	assert.EqualValues(t, 8, retired[1].GetSensorId())
	assert.Equal(t, "back-right", retired[1].GetName())

	// A stored retirement that does not list a sensor must be refused, not applied.
	unlistedID := repo.put(setupProposal{
		UserID: 1, BoardID: 10,
		Kind:          pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR,
		ChangePayload: retirePayload,
		State:         pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	})
	_, err = srv.ApproveSetupChange(setupProposalsOIDC("prop-alice"), &pb.ApproveSetupChangeRequest{ProposalId: unlistedID})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "does not list sensor")
	assert.Zero(t, repo.retireCalls, "an unlisted retirement must never reach the retire handler")
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, repo.proposal(unlistedID).State)
	assert.Contains(t, repo.proposal(unlistedID).Result, "does not list sensor")
}

func TestSetupProposals_StatusIsAppliedWaitingOrRefusedNeverAppliedWhilePending(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true
	alice := setupProposalsOIDC("prop-alice")

	addChipPayload, err := protojson.Marshal(&pb.AddSensorChipRequest{BoardId: 10})
	require.NoError(t, err)

	pendingID := repo.put(setupProposal{
		UserID: 1, BoardID: 10,
		Kind:          pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
		ChangePayload: mustJSON(t, renameBoardProposal(10, "Pending").GetRenameBoard()),
		State:         pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	})
	got, err := srv.GetSetupChangeProposal(alice, &pb.GetSetupChangeProposalRequest{ProposalId: pendingID})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_UNSPECIFIED, got.GetProposal().GetOutcome(),
		"a pending proposal is never reported applied")

	refusedID := repo.put(setupProposal{
		UserID: 1, BoardID: 10,
		Kind:          pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
		ChangePayload: mustJSON(t, renameBoardProposal(10, "Refused").GetRenameBoard()),
		State:         pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED,
		Result:        "LeafLab's reason",
	})
	got, err = srv.GetSetupChangeProposal(alice, &pb.GetSetupChangeProposalRequest{ProposalId: refusedID})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_REFUSED, got.GetProposal().GetOutcome())
	assert.Equal(t, "LeafLab's reason", got.GetProposal().GetRefusalReason())

	// An approved sensor chip change reports waiting while the board has not answered.
	changeID := int64(42)
	waitingID := repo.put(setupProposal{
		UserID: 1, BoardID: 10,
		Kind:              pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP,
		ChangePayload:     addChipPayload,
		State:             pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
		ResultingChangeID: &changeID,
	})
	got, err = srv.GetSetupChangeProposal(alice, &pb.GetSetupChangeProposalRequest{ProposalId: waitingID})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD, got.GetProposal().GetOutcome())

	no := false
	repo.sensorChangeByID[42] = sensorchange.Record{ChangeID: 42, Accepted: &no, AnswerReason: "no room on the bus"}
	got, err = srv.GetSetupChangeProposal(alice, &pb.GetSetupChangeProposalRequest{ProposalId: waitingID})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_REFUSED, got.GetProposal().GetOutcome())
	assert.Equal(t, "no room on the bus", got.GetProposal().GetRefusalReason())

	yes := true
	repo.sensorChangeByID[42] = sensorchange.Record{ChangeID: 42, Accepted: &yes}
	got, err = srv.GetSetupChangeProposal(alice, &pb.GetSetupChangeProposalRequest{ProposalId: waitingID})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, got.GetProposal().GetOutcome())

	// An approved retirement waits on the board until its config is accepted.
	retirePayload, err := protojson.Marshal(&pb.RetireSensorRequest{SensorId: 7})
	require.NoError(t, err)
	retireID := repo.put(setupProposal{
		UserID: 1, BoardID: 10,
		Kind:            pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR,
		ChangePayload:   retirePayload,
		RetireSensorIDs: []int64{7},
		State:           pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
	})
	repo.latestConfigState[10] = false
	got, err = srv.GetSetupChangeProposal(alice, &pb.GetSetupChangeProposalRequest{ProposalId: retireID})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD, got.GetProposal().GetOutcome())

	repo.latestConfigState[10] = true
	got, err = srv.GetSetupChangeProposal(alice, &pb.GetSetupChangeProposalRequest{ProposalId: retireID})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, got.GetProposal().GetOutcome())
}

func TestSetupProposals_CodesFirmwareOwnershipAndCredentialsCannotBeProposed(t *testing.T) {
	// Enrolment/re-pair codes, firmware, ownership and credential actions stay
	// refused to claim callers even with the proposal flag on.
	for method := range claimDeniedMethods {
		msg, cause, refused := claimMethodRefusalWithSetupAgentChanges(method, true)
		assert.True(t, refused, "%s must stay refused even with setup changes on", method)
		assert.Equal(t, "claim_denied_action", cause)
		assert.Contains(t, msg, "LeafLab's pages")
	}
	for method := range apitoken.CredentialDenied {
		_, _, refused := claimMethodRefusalWithSetupAgentChanges(method, true)
		assert.True(t, refused, "%s must stay refused even with setup changes on", method)
	}
	// Approve and decline stay refused to claim callers regardless of the flag.
	for _, method := range []string{claimMethodPrefix + "ApproveSetupChange", claimMethodPrefix + "DeclineSetupChange"} {
		_, _, refused := claimMethodRefusalWithSetupAgentChanges(method, true)
		assert.True(t, refused)
	}

	// The only change a proposal can carry is one of the seven setup changes.
	descriptor := (&pb.ProposeSetupChangeRequest{}).ProtoReflect().Descriptor()
	var oneof protoreflect.OneofDescriptor
	for i := 0; i < descriptor.Oneofs().Len(); i++ {
		o := descriptor.Oneofs().Get(i)
		if !o.IsSynthetic() {
			oneof = o
		}
	}
	require.NotNil(t, oneof, "ProposeSetupChangeRequest must wrap exactly one change")
	allowed := map[protoreflect.Name]bool{
		"rename_board": true, "rename_sensor": true, "set_board_location": true,
		"place_sensor": true, "add_sensor_chip": true, "rewire_chip": true, "retire_sensor": true,
	}
	assert.Equal(t, len(allowed), oneof.Fields().Len())
	for i := 0; i < oneof.Fields().Len(); i++ {
		f := oneof.Fields().Get(i)
		assert.True(t, allowed[f.Name()], "unexpected proposal change %s", f.Name())
	}

	// A firmware, ownership or credential request cannot be placed in a proposal.
	for _, msg := range []proto.Message{
		&pb.CreateEnrolmentCodeRequest{}, &pb.CreateRepairCodeRequest{},
		&pb.ImportFirmwareReleaseRequest{}, &pb.SetSetupAgentChangesRequest{},
		&pb.ReassignBoardOwnerRequest{}, &pb.ClearBoardOwnerRequest{},
	} {
		fields := (&pb.ProposeSetupChangeRequest{}).ProtoReflect().Descriptor().Fields()
		for i := 0; i < fields.Len(); i++ {
			f := fields.Get(i)
			assert.NotEqual(t, msg.ProtoReflect().Descriptor().FullName(), f.Message().FullName(),
				"%s must not be proposable", msg.ProtoReflect().Descriptor().FullName())
		}
	}
}

func TestSetupProposals_ListFiltersByBoardAndNewestFirst(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true
	alice := setupProposalsOIDC("prop-alice")

	base := time.Now()
	first := repo.put(setupProposal{
		UserID: 1, BoardID: 10, CreatedAt: base.Add(-time.Minute),
		Kind:          pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
		ChangePayload: mustJSON(t, renameBoardProposal(10, "One").GetRenameBoard()),
		State:         pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	})
	second := repo.put(setupProposal{
		UserID: 1, BoardID: 10, CreatedAt: base,
		Kind:          pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
		ChangePayload: mustJSON(t, renameBoardProposal(10, "Two").GetRenameBoard()),
		State:         pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	})
	repo.put(setupProposal{
		UserID: 1, BoardID: 20, CreatedAt: base,
		Kind:          pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
		ChangePayload: mustJSON(t, renameBoardProposal(20, "Other board").GetRenameBoard()),
		State:         pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	})

	filtered, err := srv.ListSetupChangeProposals(alice, &pb.ListSetupChangeProposalsRequest{BoardId: 10})
	require.NoError(t, err)
	require.Len(t, filtered.GetProposals(), 2)
	assert.EqualValues(t, second, filtered.GetProposals()[0].GetProposalId())
	assert.EqualValues(t, first, filtered.GetProposals()[1].GetProposalId())
	assert.Equal(t, timestamppb.New(base).AsTime(), filtered.GetProposals()[0].GetCreatedAt().AsTime())
}

func mustJSON(t *testing.T, msg proto.Message) []byte {
	t.Helper()
	raw, err := protojson.Marshal(msg)
	require.NoError(t, err)
	return raw
}
