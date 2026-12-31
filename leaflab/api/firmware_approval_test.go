package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	approveBoardID   = int64(100)
	approveReleaseID = int64(7)
)

// approveFixture is board 100 (owner 1, admin 2) reporting esp32 with mark 4,
// and an approvable release of build 5.
func approveFixture() (*fakeRepository, *fakePublisher, *LeafLabAPIServer) {
	repo, _ := firmwareFixture()
	pub := &fakePublisher{}
	repo.users["admin"] = 3
	repo.admins[3] = true
	target, mark := "esp32", int64(4)
	repo.firmwareReports[approveBoardID] = FirmwareStatusRow{HardwareTarget: &target, AntiRollbackMark: &mark}
	repo.firmwareReleases[approveReleaseID] = FirmwareReleaseRow{
		FirmwareReleaseInput: FirmwareReleaseInput{BuildNumber: 5, HardwareTarget: "esp32"},
		ReleaseID:            approveReleaseID,
	}
	return repo, pub, newOwnershipTestServer(repo, pub)
}

func approve(srv *LeafLabAPIServer, subject string, boardID, releaseID int64) (*pb.ApproveReleaseResponse, error) {
	return srv.ApproveRelease(claimsCtx(subject), &pb.ApproveReleaseRequest{BoardId: boardID, ReleaseId: releaseID})
}

func TestApproveRelease_OwnerApprovesAndNudgesBoard(t *testing.T) {
	repo, pub, srv := approveFixture()
	resp, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)
	assert.EqualValues(t, 5, resp.GetRelease().GetBuildNumber())
	assert.False(t, resp.GetApprovedAt().AsTime().IsZero())
	require.Len(t, repo.approvals, 1)
	assert.Equal(t, approveBoardID, repo.approvals[0].BoardID)
	assert.Equal(t, approveReleaseID, repo.approvals[0].ReleaseID)
	assert.EqualValues(t, 1, repo.approvals[0].ApprovedBy)
	require.Len(t, pub.published, 1)
	assert.Equal(t, "amq.topic", pub.published[0].exchange)
	assert.Equal(t, "leaflab.leaflab-aa.command", pub.published[0].routingKey)
	assert.Equal(t, []byte("ota_check"), pub.published[0].body)
}

func TestApproveRelease_OnlyCurrentOwner(t *testing.T) {
	repo, pub, srv := approveFixture()
	for _, subject := range []string{"other", "admin"} {
		_, err := approve(srv, subject, approveBoardID, approveReleaseID)
		assert.Equal(t, codes.PermissionDenied, status.Code(err), subject)
	}
	_, err := approve(srv, "owner", 999, approveReleaseID)
	assert.Equal(t, codes.NotFound, status.Code(err))
	repo.owners = map[int64]int64{}
	_, err = approve(srv, "owner", approveBoardID, approveReleaseID)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "unowned board")
	assert.Empty(t, repo.approvals)
	assert.Empty(t, pub.published)
	assert.True(t, authenticatedMethods["/leaflab.api.v1.LeafLabAPI/ApproveRelease"])
	assert.False(t, apiTokenMethods["/leaflab.api.v1.LeafLabAPI/ApproveRelease"])
}

func TestApproveRelease_Refusals(t *testing.T) {
	setMark := func(mark *int64) func(*fakeRepository) {
		return func(r *fakeRepository) {
			report := r.firmwareReports[approveBoardID]
			report.AntiRollbackMark = mark
			r.firmwareReports[approveBoardID] = report
		}
	}
	mark := func(v int64) *int64 { return &v }
	setRelease := func(mut func(*FirmwareReleaseRow)) func(*fakeRepository) {
		return func(r *fakeRepository) {
			release := r.firmwareReleases[approveReleaseID]
			mut(&release)
			r.firmwareReleases[approveReleaseID] = release
		}
	}
	now := time.Now()
	for name, tc := range map[string]struct {
		mutate func(*fakeRepository)
		code   codes.Code
		msg    string
	}{
		"no report": {func(r *fakeRepository) { delete(r.firmwareReports, approveBoardID) },
			codes.FailedPrecondition, "this board has not yet reported its build"},
		"report without target": {func(r *fakeRepository) { r.firmwareReports[approveBoardID] = FirmwareStatusRow{} },
			codes.FailedPrecondition, "this board has not yet reported its build"},
		"withdrawn": {setRelease(func(r *FirmwareReleaseRow) { r.WithdrawnAt = &now }),
			codes.FailedPrecondition, "build 5 has been withdrawn"},
		"withdrawn during insert": {func(r *fakeRepository) { r.approvalErr = ErrFirmwareReleaseWithdrawn },
			codes.FailedPrecondition, "build 5 has been withdrawn"},
		"build equals mark": {setMark(mark(5)),
			codes.FailedPrecondition, "build 5 is not newer than the board's anti-rollback mark 5"},
		"build below mark": {setMark(mark(9)),
			codes.FailedPrecondition, "build 5 is not newer than the board's anti-rollback mark 9"},
		"hardware target": {setRelease(func(r *FirmwareReleaseRow) { r.HardwareTarget = "esp32c3" }),
			codes.FailedPrecondition, `release hardware target "esp32c3" does not match the board's "esp32"`},
		"unknown release": {func(r *fakeRepository) { delete(r.firmwareReleases, approveReleaseID) },
			codes.NotFound, "release 7 not found"},
		"insert failure": {func(r *fakeRepository) { r.approvalErr = errors.New("boom") },
			codes.Internal, "approve release failed"},
	} {
		t.Run(name, func(t *testing.T) {
			repo, pub, srv := approveFixture()
			tc.mutate(repo)
			_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
			assert.Equal(t, tc.code, status.Code(err))
			assert.Equal(t, tc.msg, status.Convert(err).Message())
			assert.Empty(t, repo.approvals)
			assert.Empty(t, pub.published)
		})
	}

	// A zero mark is stored as NULL and refuses nothing.
	repo, _, srv := approveFixture()
	setMark(nil)(repo)
	_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	assert.NoError(t, err)
}

type approveDownPublisher struct{}

func (approveDownPublisher) Publish(context.Context, string, string, interface{}) error {
	return errors.New("broker down")
}

func TestApproveRelease_FailedNudgeStillApproves(t *testing.T) {
	repo, _, srv := approveFixture()
	srv.publisher = approveDownPublisher{}
	_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)
	assert.Len(t, repo.approvals, 1)
}

// A report from before the current ownership cannot back an approval, even
// though the board reported once; the owner is told to wait for a report.
func TestApproveRelease_ReportBeforeOwnershipRefused(t *testing.T) {
	repo, pub, srv := approveFixture()
	setFirmwareWindow(repo, firmwareWindowStart.Add(-time.Hour), true)
	_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.ErrorContains(t, err, "has not yet reported its build")
	assert.Empty(t, repo.approvals)
	assert.Empty(t, pub.published)
}

// A report from the current ownership backs the approval; admins without
// ownership are still refused.
func TestApproveRelease_ReportFromOwnershipAccepted(t *testing.T) {
	repo, _, srv := approveFixture()
	setFirmwareWindow(repo, firmwareWindowStart.Add(time.Hour), true)
	_, err := approve(srv, "admin", approveBoardID, approveReleaseID)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "admin is not the owner")
	_, err = approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)
	assert.Len(t, repo.approvals, 1)
}

func TestApproveRelease_FullHistoryKeepsOldReport(t *testing.T) {
	repo, _, srv := approveFixture()
	setFirmwareWindow(repo, firmwareWindowStart.Add(-time.Hour), false)
	_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)
	assert.Len(t, repo.approvals, 1)
}
