package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// statusReleasesFixture is approveFixture (esp32, mark 4) with releases that
// are old, equal to the mark, approvable, withdrawn and for other hardware.
func statusReleasesFixture() (*fakeRepository, *LeafLabAPIServer) {
	repo, _, srv := approveFixture()
	now := time.Now()
	add := func(id, build int64, target string, withdrawn *time.Time) {
		repo.firmwareReleases[id] = FirmwareReleaseRow{
			FirmwareReleaseInput: FirmwareReleaseInput{BuildNumber: build, HardwareTarget: target},
			ReleaseID:            id,
			WithdrawnAt:          withdrawn,
		}
	}
	add(1, 3, "esp32", nil)
	add(2, 4, "esp32", nil)
	add(8, 8, "esp32", nil)
	add(9, 9, "esp32", &now)
	add(10, 10, "esp32c3", nil)
	return repo, srv
}

func statusReleases(t *testing.T, srv *LeafLabAPIServer) *pb.GetBoardFirmwareStatusResponse {
	t.Helper()
	resp, err := srv.GetBoardFirmwareStatus(claimsCtx("owner"), &pb.GetBoardFirmwareStatusRequest{BoardId: approveBoardID})
	require.NoError(t, err)
	return resp
}

func statusReleaseBuilds(releases []*pb.FirmwareRelease) []int64 {
	var out []int64
	for _, r := range releases {
		out = append(out, r.GetBuildNumber())
	}
	return out
}

func TestGetBoardFirmwareStatus_ApprovableReleasesFiltered(t *testing.T) {
	_, srv := statusReleasesFixture()
	resp := statusReleases(t, srv)
	assert.Equal(t, []int64{8, 5}, statusReleaseBuilds(resp.GetApprovableReleases()))
	assert.Nil(t, resp.GetPendingRelease())

	// Every listed release is one ApproveRelease accepts.
	for _, r := range resp.GetApprovableReleases() {
		_, err := approve(srv, "owner", approveBoardID, r.GetReleaseId())
		assert.NoError(t, err, "build %d", r.GetBuildNumber())
	}
}

func TestGetBoardFirmwareStatus_PendingRelease(t *testing.T) {
	_, srv := statusReleasesFixture()
	_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)
	assert.EqualValues(t, 5, statusReleases(t, srv).GetPendingRelease().GetBuildNumber())
}

func TestGetBoardFirmwareStatus_NoMarkOrNoTarget(t *testing.T) {
	repo, srv := statusReleasesFixture()
	target := "esp32"
	repo.firmwareReports[approveBoardID] = FirmwareStatusRow{HardwareTarget: &target}
	assert.Equal(t, []int64{8, 5, 4, 3}, statusReleaseBuilds(statusReleases(t, srv).GetApprovableReleases()))

	repo.firmwareReports[approveBoardID] = FirmwareStatusRow{}
	assert.Empty(t, statusReleases(t, srv).GetApprovableReleases())

	delete(repo.firmwareReports, approveBoardID)
	resp := statusReleases(t, srv)
	assert.False(t, resp.GetReported())
	assert.Empty(t, resp.GetApprovableReleases())
}

func TestGetBoardFirmwareStatus_ReleasesHiddenFromNonOwners(t *testing.T) {
	_, srv := statusReleasesFixture()
	for _, subject := range []string{"other", "admin"} {
		resp, err := srv.GetBoardFirmwareStatus(claimsCtx(subject), &pb.GetBoardFirmwareStatusRequest{BoardId: approveBoardID})
		assert.Equal(t, codes.PermissionDenied, status.Code(err), subject)
		assert.Nil(t, resp, subject)
	}
}

func TestGetBoardFirmwareHistory(t *testing.T) {
	repo, srv := statusReleasesFixture()
	report := repo.firmwareReports[approveBoardID]
	running := int64(4)
	report.RunningBuild = &running
	repo.firmwareReports[approveBoardID] = report
	_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)

	resp, err := srv.GetBoardFirmwareHistory(claimsCtx("owner"), &pb.GetBoardFirmwareHistoryRequest{BoardId: approveBoardID})
	require.NoError(t, err)
	var builds []int64
	byBuild := map[int64]*pb.BoardFirmwareHistoryEntry{}
	for _, e := range resp.GetReleases() {
		builds = append(builds, e.GetRelease().GetBuildNumber())
		byBuild[e.GetRelease().GetBuildNumber()] = e
	}
	// Newest first, withdrawn included, other hardware left out.
	assert.Equal(t, []int64{9, 8, 5, 4, 3}, builds)
	assert.NotNil(t, byBuild[9].GetRelease().GetWithdrawnAt())
	assert.False(t, byBuild[9].GetApprovable())
	assert.True(t, byBuild[8].GetApprovable())
	assert.Equal(t, pb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_PENDING, byBuild[5].GetApprovalState())
	assert.False(t, byBuild[5].GetApprovable())
	assert.True(t, byBuild[4].GetRunning())
	assert.False(t, byBuild[3].GetApprovable())

	for _, subject := range []string{"other", "admin"} {
		_, err := srv.GetBoardFirmwareHistory(claimsCtx(subject), &pb.GetBoardFirmwareHistoryRequest{BoardId: approveBoardID})
		assert.Equal(t, codes.PermissionDenied, status.Code(err), subject)
	}
}

func TestGetBoardFirmwareHistory_NeverReported(t *testing.T) {
	repo, srv := statusReleasesFixture()
	delete(repo.firmwareReports, approveBoardID)
	resp, err := srv.GetBoardFirmwareHistory(claimsCtx("owner"), &pb.GetBoardFirmwareHistoryRequest{BoardId: approveBoardID})
	require.NoError(t, err)
	assert.Empty(t, resp.GetReleases())
}
