//go:build integration

package main

// Two-owner cases for the setup change proposal RPCs: only the proposing
// signed-in user may read, approve or decline a proposal, and verification
// credentials never participate.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["ProposeSetupChange"] = twoOwnerSetupProposalPropose
	twoOwnerCases["GetSetupChangeProposal"] = twoOwnerSetupProposalGet
	twoOwnerCases["ListSetupChangeProposals"] = twoOwnerSetupProposalList
	twoOwnerCases["ApproveSetupChange"] = twoOwnerSetupProposalApprove
	twoOwnerCases["DeclineSetupChange"] = twoOwnerSetupProposalDecline
}

func twoOwnerSetupProposalsEnable(t *testing.T, f *twoOwnerFixture, callers ...twoOwnerCaller) {
	t.Helper()
	for _, c := range callers {
		_, err := f.client.SetSetupAgentChanges(f.as(c), &pb.SetSetupAgentChangesRequest{Enabled: true})
		require.NoError(t, err)
	}
}

func twoOwnerSetupProposalRenameBoard(f *twoOwnerFixture, caller twoOwnerCaller, boardID int64, name string) (*pb.ProposeSetupChangeResponse, error) {
	return f.client.ProposeSetupChange(f.as(caller), &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_RenameBoard{
			RenameBoard: &pb.RenameBoardRequest{BoardId: boardID, Name: name},
		},
	})
}

func twoOwnerSetupProposalCreate(t *testing.T, f *twoOwnerFixture, caller twoOwnerCaller, boardID int64, name string) int64 {
	t.Helper()
	resp, err := twoOwnerSetupProposalRenameBoard(f, caller, boardID, name)
	require.NoError(t, err)
	id := resp.GetProposal().GetProposalId()
	require.NotZero(t, id)
	return id
}

func twoOwnerSetupBoardName(t *testing.T, f *twoOwnerFixture, boardID int64) string {
	t.Helper()
	var name *string
	require.NoError(t, f.pool.QueryRow(f.ctx, `SELECT name FROM board WHERE board_id = $1`, boardID).Scan(&name))
	if name == nil {
		return ""
	}
	return *name
}

// twoOwnerSetupProposalDecisionTries are callers refused on ownerA's proposal:
// other signed-in users (including an admin) get NotFound, while callers the
// auth layer or handler refuses get PermissionDenied.
func twoOwnerSetupProposalDecisionTries(f *twoOwnerFixture) []twoOwnerBoardWriteTry {
	return []twoOwnerBoardWriteTry{
		{"ownerB", f.ownerB, codes.NotFound},
		{"admin", f.admin, codes.NotFound},
		{"noRow", f.noRow, codes.PermissionDenied},
		{"grantA", f.grantA, codes.PermissionDenied},
		{"tokenRead", f.tokenReadA, codes.PermissionDenied},
		{"tokenChange", f.tokenChangeA, codes.PermissionDenied},
		{"agent", f.agentA, codes.PermissionDenied},
	}
}

func twoOwnerSetupProposalPropose(t *testing.T, f *twoOwnerFixture) {
	// The feature flag off refuses every propose, even with the user setting on.
	t.Setenv(envSetupAgentChangesEnabled, "false")
	twoOwnerSetupProposalsEnable(t, f, f.ownerA)
	_, err := twoOwnerSetupProposalRenameBoard(f, f.ownerA, f.boardA, "Flag Off")
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "setup agent is read-only")
	assert.Equal(t, "", twoOwnerSetupBoardName(t, f, f.boardA))

	t.Setenv(envSetupAgentChangesEnabled, "true")

	// The user's setting is off by default: refuse and say where to allow it.
	twoOwnerBoardWriteRefused(t, f, "ownerB setting off", f.ownerB, codes.PermissionDenied,
		func(ctx context.Context) error {
			_, err := f.client.ProposeSetupChange(ctx, &pb.ProposeSetupChangeRequest{
				Change: &pb.ProposeSetupChangeRequest_RenameBoard{
					RenameBoard: &pb.RenameBoardRequest{BoardId: f.boardB, Name: "B Greenhouse"},
				},
			})
			return err
		})
	_, err = twoOwnerSetupProposalRenameBoard(f, f.ownerB, f.boardB, "B Greenhouse")
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "/settings")

	twoOwnerSetupProposalsEnable(t, f, f.ownerB)

	// Refused on ownerA's board: other owners, admin, no-row, grant and credentials.
	proposeA := func(ctx context.Context) error {
		_, err := f.client.ProposeSetupChange(ctx, &pb.ProposeSetupChangeRequest{
			Change: &pb.ProposeSetupChangeRequest_RenameBoard{
				RenameBoard: &pb.RenameBoardRequest{BoardId: f.boardA, Name: "A Greenhouse"},
			},
		})
		return err
	}
	for _, try := range []twoOwnerBoardWriteTry{
		{"ownerB", f.ownerB, codes.PermissionDenied},
		{"admin", f.admin, codes.PermissionDenied},
		{"noRow", f.noRow, codes.PermissionDenied},
		{"grantA", f.grantA, codes.PermissionDenied},
		{"tokenRead", f.tokenReadA, codes.PermissionDenied},
		{"tokenChange", f.tokenChangeA, codes.PermissionDenied},
		{"agent", f.agentA, codes.PermissionDenied},
	} {
		twoOwnerBoardWriteRefused(t, f, try.who, try.c, try.code, proposeA)
	}
	twoOwnerBoardWriteRefused(t, f, "ownerA on ownerB's board", f.ownerA, codes.PermissionDenied,
		func(ctx context.Context) error {
			_, err := f.client.ProposeSetupChange(ctx, &pb.ProposeSetupChangeRequest{
				Change: &pb.ProposeSetupChangeRequest_RenameBoard{
					RenameBoard: &pb.RenameBoardRequest{BoardId: f.boardB, Name: "Hijacked"},
				},
			})
			return err
		})

	// The owner proposes on their own board; nothing is applied yet.
	resp, err := twoOwnerSetupProposalRenameBoard(f, f.ownerA, f.boardA, "Greenhouse")
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING, resp.GetProposal().GetState())
	assert.Equal(t, pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD, resp.GetProposal().GetKind())
	assert.Contains(t, resp.GetApprovalUrl(), "/setup/changes/")
	assert.Equal(t, "", twoOwnerSetupBoardName(t, f, f.boardA),
		"proposing must not apply the change")

	// ownerB can propose on their own board once their setting is on.
	bResp, err := twoOwnerSetupProposalRenameBoard(f, f.ownerB, f.boardB, "B Greenhouse")
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING, bResp.GetProposal().GetState())
	assert.Equal(t, "", twoOwnerSetupBoardName(t, f, f.boardB))
}

func twoOwnerSetupProposalGet(t *testing.T, f *twoOwnerFixture) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	twoOwnerSetupProposalsEnable(t, f, f.ownerA, f.ownerB)
	idA := twoOwnerSetupProposalCreate(t, f, f.ownerA, f.boardA, "A Greenhouse")
	idB := twoOwnerSetupProposalCreate(t, f, f.ownerB, f.boardB, "B Greenhouse")

	get := func(c twoOwnerCaller, id int64) (*pb.GetSetupChangeProposalResponse, error) {
		return f.client.GetSetupChangeProposal(f.as(c), &pb.GetSetupChangeProposalRequest{ProposalId: id})
	}

	resp, err := get(f.ownerA, idA)
	require.NoError(t, err)
	assert.Equal(t, idA, resp.GetProposal().GetProposalId())

	// Another owner, an admin, and a sign-in with no user row cannot read it.
	for _, c := range []twoOwnerCurrentNamed{{"ownerB", f.ownerB}, {"admin", f.admin}, {"noRow", f.noRow}} {
		_, err := get(c.caller, idA)
		require.Equalf(t, codes.NotFound, status.Code(err), "%s: %v", c.name, err)
	}
	// The grant-client sign-in acts as ownerA and sees only ownerA's proposal.
	resp, err = get(f.grantA, idA)
	require.NoError(t, err)
	assert.Equal(t, idA, resp.GetProposal().GetProposalId())

	// API tokens and agent credentials are refused outright.
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := get(c.caller, idA)
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}

	resp, err = get(f.ownerB, idB)
	require.NoError(t, err)
	assert.Equal(t, idB, resp.GetProposal().GetProposalId())
}

func twoOwnerSetupProposalList(t *testing.T, f *twoOwnerFixture) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	twoOwnerSetupProposalsEnable(t, f, f.ownerA, f.ownerB)
	idA := twoOwnerSetupProposalCreate(t, f, f.ownerA, f.boardA, "A Greenhouse")
	idB := twoOwnerSetupProposalCreate(t, f, f.ownerB, f.boardB, "B Greenhouse")

	ids := func(resp *pb.ListSetupChangeProposalsResponse) []int64 {
		out := make([]int64, 0, len(resp.GetProposals()))
		for _, p := range resp.GetProposals() {
			out = append(out, p.GetProposalId())
		}
		return out
	}
	list := func(c twoOwnerCaller, boardID int64) (*pb.ListSetupChangeProposalsResponse, error) {
		return f.client.ListSetupChangeProposals(f.as(c), &pb.ListSetupChangeProposalsRequest{BoardId: boardID})
	}

	for _, c := range []twoOwnerCurrentNamed{
		{"ownerA", f.ownerA}, {"grantA", f.grantA},
	} {
		resp, err := list(c.caller, 0)
		require.NoErrorf(t, err, "%s", c.name)
		assert.Equalf(t, []int64{idA}, ids(resp), "%s must see only ownerA's proposals", c.name)
	}
	resp, err := list(f.ownerB, 0)
	require.NoError(t, err)
	assert.Equal(t, []int64{idB}, ids(resp), "ownerB must see only its own proposals")
	resp, err = list(f.ownerA, f.boardB)
	require.NoError(t, err)
	assert.Empty(t, ids(resp), "a board filter must not expose another owner's proposals")

	for _, c := range []twoOwnerCurrentNamed{{"admin", f.admin}, {"noRow", f.noRow}} {
		resp, err := list(c.caller, 0)
		require.NoErrorf(t, err, "%s", c.name)
		assert.Emptyf(t, ids(resp), "%s must see no proposals", c.name)
	}
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := list(c.caller, 0)
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

func twoOwnerSetupProposalApprove(t *testing.T, f *twoOwnerFixture) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	twoOwnerSetupProposalsEnable(t, f, f.ownerA, f.ownerB)
	id := twoOwnerSetupProposalCreate(t, f, f.ownerA, f.boardA, "Approved Greenhouse")

	approve := func(c twoOwnerCaller, id int64) (*pb.ApproveSetupChangeResponse, error) {
		return f.client.ApproveSetupChange(f.as(c), &pb.ApproveSetupChangeRequest{ProposalId: id})
	}
	// Only the proposing user's own web UI sign-in may approve.
	for _, try := range twoOwnerSetupProposalDecisionTries(f) {
		twoOwnerBoardWriteRefused(t, f, try.who, try.c, try.code, func(ctx context.Context) error {
			_, err := f.client.ApproveSetupChange(ctx, &pb.ApproveSetupChangeRequest{ProposalId: id})
			return err
		})
	}
	assert.Equal(t, "", twoOwnerSetupBoardName(t, f, f.boardA),
		"refused approves must not apply anything")

	resp, err := approve(f.ownerA, id)
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, resp.GetProposal().GetState())
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, resp.GetProposal().GetOutcome())
	assert.NotNil(t, resp.GetProposal().GetAppliedAt())
	assert.Equal(t, "Approved Greenhouse", twoOwnerSetupBoardName(t, f, f.boardA))

	// One approval applies the stored change once.
	_, err = approve(f.ownerA, id)
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, "Approved Greenhouse", twoOwnerSetupBoardName(t, f, f.boardA))

	// The setting is rechecked at approve: turning it off refuses and records a refusal.
	id2 := twoOwnerSetupProposalCreate(t, f, f.ownerA, f.boardA, "Setting Off Greenhouse")
	_, err = f.client.SetSetupAgentChanges(f.as(f.ownerA), &pb.SetSetupAgentChangesRequest{Enabled: false})
	require.NoError(t, err)
	_, err = approve(f.ownerA, id2)
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "/settings")
	assert.Equal(t, "Approved Greenhouse", twoOwnerSetupBoardName(t, f, f.boardA))
	got, err := f.client.GetSetupChangeProposal(f.as(f.ownerA), &pb.GetSetupChangeProposalRequest{ProposalId: id2})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, got.GetProposal().GetState())
}

func twoOwnerSetupProposalDecline(t *testing.T, f *twoOwnerFixture) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	twoOwnerSetupProposalsEnable(t, f, f.ownerA)
	id := twoOwnerSetupProposalCreate(t, f, f.ownerA, f.boardA, "Declined Greenhouse")

	for _, try := range twoOwnerSetupProposalDecisionTries(f) {
		twoOwnerBoardWriteRefused(t, f, try.who, try.c, try.code, func(ctx context.Context) error {
			_, err := f.client.DeclineSetupChange(ctx, &pb.DeclineSetupChangeRequest{ProposalId: id})
			return err
		})
	}

	resp, err := f.client.DeclineSetupChange(f.as(f.ownerA), &pb.DeclineSetupChangeRequest{ProposalId: id})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED, resp.GetProposal().GetState())
	assert.NotNil(t, resp.GetProposal().GetDecidedAt())
	assert.Equal(t, "", twoOwnerSetupBoardName(t, f, f.boardA),
		"declining must not apply the change")

	// A declined proposal can be neither approved nor declined again.
	_, err = f.client.ApproveSetupChange(f.as(f.ownerA), &pb.ApproveSetupChangeRequest{ProposalId: id})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	_, err = f.client.DeclineSetupChange(f.as(f.ownerA), &pb.DeclineSetupChangeRequest{ProposalId: id})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, "", twoOwnerSetupBoardName(t, f, f.boardA))
}
