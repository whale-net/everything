package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/enrolment"
)

func TestCreateEnrolmentCode_AnySignedInUser(t *testing.T) {
	repo := newFakeRepository()
	repo.users["u-sub"] = 7
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	resp, err := srv.CreateEnrolmentCode(claimsCtx("u-sub"), &pb.CreateEnrolmentCodeRequest{})
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Code)
	assert.NotNil(t, resp.ExpiresAt)
	require.Len(t, repo.issuedCodes, 1)
	assert.Equal(t, enrolment.KindEnrol, repo.issuedCodes[0].kind)
	assert.EqualValues(t, 7, repo.issuedCodes[0].issuer)
	assert.Nil(t, repo.issuedCodes[0].boardID)
}

func TestCreateEnrolmentCode_UnknownUser_Refused(t *testing.T) {
	repo := newFakeRepository()
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.CreateEnrolmentCode(claimsCtx("nobody"), &pb.CreateEnrolmentCodeRequest{})
	require.Error(t, err)
	assert.Empty(t, repo.issuedCodes)
}

func TestCreateRepairCode_OwnerOnly(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner"] = 1
	repo.users["other"] = 2
	repo.boardIdentity[100] = BoardIdentity{}
	repo.owners[100] = 1
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.CreateRepairCode(claimsCtx("other"), &pb.CreateRepairCodeRequest{BoardId: 100})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.issuedCodes)

	resp, err := srv.CreateRepairCode(claimsCtx("owner"), &pb.CreateRepairCodeRequest{BoardId: 100})
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Code)
	require.Len(t, repo.issuedCodes, 1)
	assert.Equal(t, enrolment.KindRepair, repo.issuedCodes[0].kind)
	require.NotNil(t, repo.issuedCodes[0].boardID)
	assert.EqualValues(t, 100, *repo.issuedCodes[0].boardID)
}

func TestCreateRepairCode_UnownedAndMissingBoard_Refused(t *testing.T) {
	repo := newFakeRepository()
	repo.users["u"] = 1
	repo.boardIdentity[100] = BoardIdentity{}
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.CreateRepairCode(claimsCtx("u"), &pb.CreateRepairCodeRequest{BoardId: 100})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = srv.CreateRepairCode(claimsCtx("u"), &pb.CreateRepairCodeRequest{BoardId: 999})
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.issuedCodes)
}
