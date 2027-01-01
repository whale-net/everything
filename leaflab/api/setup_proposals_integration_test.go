//go:build integration

// Real-Postgres coverage for setup change proposals: the atomic pending
// transition under concurrent approves and one approval applying exactly once.
package main

import (
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func TestSetupProposalStore_TransitionIsAtomicUnderConcurrentApproves(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	userID := seedLeafLabUser(t, pool, "prop-int-atomic-user")
	boardID := seedBoard(t, pool, "dev-prop-int-atomic")

	payload, err := protojson.Marshal(&pb.RenameBoardRequest{BoardId: boardID, Name: "Greenhouse"})
	require.NoError(t, err)
	id, err := repo.CreateSetupChangeProposal(ctx, setupProposal{
		UserID: userID, BoardID: boardID,
		Kind:          pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
		ChangePayload: payload,
		State:         pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	})
	require.NoError(t, err)

	const attempts = 10
	var wg sync.WaitGroup
	moved := make([]bool, attempts)
	errs := make([]error, attempts)
	for i := range attempts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			moved[i], errs[i] = repo.TransitionSetupChangeProposal(ctx, id,
				pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, "", nil)
		}(i)
	}
	wg.Wait()

	successes := 0
	for i := range attempts {
		require.NoError(t, errs[i])
		if moved[i] {
			successes++
		}
	}
	assert.Equal(t, 1, successes, "exactly one concurrent transition may win the pending row")

	stored, found, err := repo.GetSetupChangeProposal(ctx, id)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, stored.State)
	assert.NotNil(t, stored.DecidedAt)
	assert.NotNil(t, stored.AppliedAt)

	// A decided proposal can no longer be moved, including to declined.
	again, err := repo.TransitionSetupChangeProposal(ctx, id,
		pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED, "", nil)
	require.NoError(t, err)
	assert.False(t, again)
}

func TestSetupProposalStore_ListIsNewestFirstAndScopedToUserAndBoard(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	aliceID := seedLeafLabUser(t, pool, "prop-int-list-alice")
	bobID := seedLeafLabUser(t, pool, "prop-int-list-bob")
	boardOne := seedBoard(t, pool, "dev-prop-int-list-1")
	boardTwo := seedBoard(t, pool, "dev-prop-int-list-2")

	insert := func(userID, boardID int64, name string) int64 {
		payload, err := protojson.Marshal(&pb.RenameBoardRequest{BoardId: boardID, Name: name})
		require.NoError(t, err)
		id, err := repo.CreateSetupChangeProposal(ctx, setupProposal{
			UserID: userID, BoardID: boardID,
			Kind:          pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
			ChangePayload: payload,
			State:         pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
		})
		require.NoError(t, err)
		return id
	}
	first := insert(aliceID, boardOne, "One")
	second := insert(aliceID, boardOne, "Two")
	third := insert(aliceID, boardTwo, "Three")
	other := insert(bobID, boardOne, "Bob's")

	listed, err := repo.ListSetupChangeProposals(ctx, aliceID, 0)
	require.NoError(t, err)
	require.Len(t, listed, 3)
	assert.Equal(t, third, listed[0].ProposalID)
	assert.Equal(t, second, listed[1].ProposalID)
	assert.Equal(t, first, listed[2].ProposalID)

	filtered, err := repo.ListSetupChangeProposals(ctx, aliceID, boardOne)
	require.NoError(t, err)
	require.Len(t, filtered, 2)
	assert.Equal(t, second, filtered[0].ProposalID)
	assert.Equal(t, first, filtered[1].ProposalID)

	bobs, err := repo.ListSetupChangeProposals(ctx, bobID, 0)
	require.NoError(t, err)
	require.Len(t, bobs, 1)
	assert.Equal(t, other, bobs[0].ProposalID)
}

func TestSetupProposals_ApproveAppliesTheStoredChangeOnce(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	aliceID := seedLeafLabUser(t, pool, "prop-int-approve-alice")
	boardID := seedBoard(t, pool, "dev-prop-int-approve")
	openBoardOwnerHistory(t, pool, boardID, aliceID)
	require.NoError(t, repo.SetSetupAgentChangesEnabled(ctx, aliceID, true))
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())
	alice := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "prop-int-approve-alice"})

	proposed, err := srv.ProposeSetupChange(alice, &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_RenameBoard{
			RenameBoard: &pb.RenameBoardRequest{BoardId: boardID, Name: "Greenhouse"},
		},
	})
	require.NoError(t, err)
	id := proposed.GetProposal().GetProposalId()
	require.NotZero(t, id)

	var nameBefore *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM board WHERE board_id = $1`, boardID).Scan(&nameBefore))
	assert.NotEqual(t, "Greenhouse", nameBefore)

	approved, err := srv.ApproveSetupChange(alice, &pb.ApproveSetupChangeRequest{ProposalId: id})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, approved.GetProposal().GetState())
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, approved.GetProposal().GetOutcome())
	assert.NotNil(t, approved.GetProposal().GetAppliedAt())

	var nameAfter string
	require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM board WHERE board_id = $1`, boardID).Scan(&nameAfter))
	assert.Equal(t, "Greenhouse", nameAfter)

	// The approval applies once: a second approve is refused and changes nothing.
	_, err = srv.ApproveSetupChange(alice, &pb.ApproveSetupChangeRequest{ProposalId: id})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM board WHERE board_id = $1`, boardID).Scan(&nameAfter))
	assert.Equal(t, "Greenhouse", nameAfter)
}
