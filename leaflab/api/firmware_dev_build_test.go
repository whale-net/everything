package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// devBuildStatus reports the board running build (0: none) on esp32 and reads
// its status as the owner. statusReleasesFixture publishes esp32 builds 3, 4,
// 5 and 8, a withdrawn 9 and an esp32c3 10.
func devBuildStatus(t *testing.T, repo *fakeRepository, srv *LeafLabAPIServer, build int64, devOTA bool) *pb.GetBoardFirmwareStatusResponse {
	t.Helper()
	report := repo.firmwareReports[approveBoardID]
	report.RunningBuild, report.DevOTA = nil, devOTA
	if build != 0 {
		report.RunningBuild = &build
	}
	repo.firmwareReports[approveBoardID] = report
	return statusReleases(t, srv)
}

func TestGetBoardFirmwareStatus_DevBuild(t *testing.T) {
	for name, build := range map[string]int64{
		"unmatched":                     77,
		"release for other hardware":    10,
		"report without a build number": 0,
	} {
		t.Run(name, func(t *testing.T) {
			repo, srv := statusReleasesFixture()
			resp := devBuildStatus(t, repo, srv, build, true)
			assert.True(t, resp.GetDevBuild())
			assert.Empty(t, resp.GetDevBuildCommit())
		})
	}
}

func TestGetBoardFirmwareStatus_WithdrawnReleaseIsNotDevBuild(t *testing.T) {
	for name, devOTA := range map[string]bool{"dev updates on": true, "dev updates off": false} {
		t.Run(name, func(t *testing.T) {
			repo, srv := statusReleasesFixture()
			repo.devOfferCommits = map[[2]int64]string{{approveBoardID, 9}: "deadbeef"}
			resp := devBuildStatus(t, repo, srv, 9, devOTA)
			assert.False(t, resp.GetDevBuild())
			assert.Empty(t, resp.GetDevBuildCommit())
			// Counting as published does not make it approvable again.
			assert.NotContains(t, statusReleaseBuilds(resp.GetApprovableReleases()), int64(9))
			_, err := approve(srv, "owner", approveBoardID, 9)
			assert.Error(t, err)
		})
	}
}

func TestGetBoardFirmwareStatus_DevBuildWithoutHardwareTarget(t *testing.T) {
	repo, srv := statusReleasesFixture()
	build := int64(5)
	repo.firmwareReports[approveBoardID] = FirmwareStatusRow{RunningBuild: &build}
	assert.True(t, statusReleases(t, srv).GetDevBuild())
}

func TestGetBoardFirmwareStatus_DevBuildCommit(t *testing.T) {
	repo, srv := statusReleasesFixture()
	repo.devOfferCommits = map[[2]int64]string{
		{approveBoardID, 77}:     "deadbeef-dirty",
		{approveBoardID + 1, 78}: "otherboard",
	}
	resp := devBuildStatus(t, repo, srv, 77, true)
	assert.True(t, resp.GetDevBuild())
	assert.Equal(t, "deadbeef-dirty", resp.GetDevBuildCommit())

	resp = devBuildStatus(t, repo, srv, 78, true)
	assert.True(t, resp.GetDevBuild())
	assert.Empty(t, resp.GetDevBuildCommit(), "another board's offer")
}

func TestGetBoardFirmwareStatus_PublishedReleaseIsNotDevBuild(t *testing.T) {
	for name, devOTA := range map[string]bool{"dev updates on": true, "dev updates off": false} {
		t.Run(name, func(t *testing.T) {
			repo, srv := statusReleasesFixture()
			// A dev offer of the same build does not make a release a dev build.
			repo.devOfferCommits = map[[2]int64]string{{approveBoardID, 5}: "deadbeef"}
			resp := devBuildStatus(t, repo, srv, 5, devOTA)
			assert.False(t, resp.GetDevBuild())
			assert.Empty(t, resp.GetDevBuildCommit())
		})
	}
}

func TestGetBoardFirmwareStatus_NeverReportedIsNotDevBuild(t *testing.T) {
	repo, srv := statusReleasesFixture()
	delete(repo.firmwareReports, approveBoardID)
	assert.False(t, statusReleases(t, srv).GetDevBuild())
}

func TestGetBoardFirmwareStatus_DevBuildHiddenFromNonOwners(t *testing.T) {
	repo, srv := statusReleasesFixture()
	repo.devOfferCommits = map[[2]int64]string{{approveBoardID, 77}: "deadbeef"}
	require.True(t, devBuildStatus(t, repo, srv, 77, true).GetDevBuild())

	for _, subject := range []string{"other", "admin", "nobody"} {
		resp, err := srv.GetBoardFirmwareStatus(claimsCtx(subject), &pb.GetBoardFirmwareStatusRequest{BoardId: approveBoardID})
		assert.Equal(t, codes.NotFound, status.Code(err), subject)
		assert.Nil(t, resp, subject)
	}
}
