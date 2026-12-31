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
	needsApprovalOldMarker = "marker-old"
	needsApprovalNewMarker = "marker-new"
)

// needsApprovalFixture is approveFixture with board 100 listed, reporting the
// old marker, and release 7 (build 5) published with the new one.
func needsApprovalFixture() (*fakeRepository, *LeafLabAPIServer) {
	repo, _, srv := approveFixture()
	needsApprovalSetReport(repo, func(r *FirmwareStatusRow) {
		marker := needsApprovalOldMarker
		r.TrustAnchorMarker = &marker
	})
	needsApprovalSetRelease(repo, func(r *FirmwareReleaseRow) { r.TrustAnchorMarker = needsApprovalNewMarker })
	repo.boardsWithState = []BoardWithReadingRow{
		{BoardID: approveBoardID, DeviceID: "leaflab-aa", Owner: &OwnerRow{LeafLabUserID: 1}},
	}
	return repo, srv
}

func needsApprovalSetReport(repo *fakeRepository, mutate func(*FirmwareStatusRow)) {
	report := repo.firmwareReports[approveBoardID]
	mutate(&report)
	repo.firmwareReports[approveBoardID] = report
}

func needsApprovalSetRelease(repo *fakeRepository, mutate func(*FirmwareReleaseRow)) {
	release := repo.firmwareReleases[approveReleaseID]
	mutate(&release)
	repo.firmwareReleases[approveReleaseID] = release
}

func needsApprovalAddRelease(repo *fakeRepository, id, build int64, target, marker string) {
	repo.firmwareReleases[id] = FirmwareReleaseRow{
		FirmwareReleaseInput: FirmwareReleaseInput{BuildNumber: build, HardwareTarget: target, TrustAnchorMarker: marker},
		ReleaseID:            id,
	}
}

func needsApprovalList(t *testing.T, srv *LeafLabAPIServer, ctx context.Context) []*pb.BoardWithState {
	t.Helper()
	resp, err := srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	return resp.GetBoards()
}

// needsApprovalOffered checks the list and the board page agree, and returns
// the build the page offers (0 when there is no notice).
func needsApprovalOffered(t *testing.T, srv *LeafLabAPIServer) int64 {
	t.Helper()
	boards := needsApprovalList(t, srv, claimsCtx("owner"))
	require.Len(t, boards, 1)
	build := statusReleases(t, srv).GetApprovalNeededRelease().GetBuildNumber()
	assert.Equal(t, build != 0, boards[0].GetNeedsFirmwareApproval(), "list and board page disagree")
	return build
}

func TestNeedsFirmwareApproval(t *testing.T) {
	now := time.Now()
	approval := func(state string, releaseID int64) func(*fakeRepository) {
		return func(r *fakeRepository) {
			r.approvals = append(r.approvals, FirmwareApprovalRow{BoardID: approveBoardID, ReleaseID: releaseID, State: state})
		}
	}
	report := func(mutate func(*FirmwareStatusRow)) func(*fakeRepository) {
		return func(r *fakeRepository) { needsApprovalSetReport(r, mutate) }
	}
	release := func(mutate func(*FirmwareReleaseRow)) func(*fakeRepository) {
		return func(r *fakeRepository) { needsApprovalSetRelease(r, mutate) }
	}
	for name, tc := range map[string]struct {
		mutate func(*fakeRepository)
		want   int64 // offered build, 0 for no notice
	}{
		"mismatch, published, not approved": {func(*fakeRepository) {}, 5},
		"withdrawn":                         {release(func(r *FirmwareReleaseRow) { r.WithdrawnAt = &now }), 0},
		"pending approval":                  {approval("pending", approveReleaseID), 0},
		"installed approval":                {approval("installed", approveReleaseID), 0},
		"cancelled approval":                {approval("cancelled", approveReleaseID), 5},
		"superseded approval":               {approval("superseded", approveReleaseID), 5},
		"approval of another release":       {approval("pending", 999), 5},
		"dev image with no recorded release": {report(func(r *FirmwareStatusRow) {
			build := int64(900000)
			r.RunningBuild, r.DevOTA = &build, true
		}), 5},
		"USB image with no running build": {report(func(r *FirmwareStatusRow) { r.RunningBuild = nil }), 5},
		"different hardware target":       {release(func(r *FirmwareReleaseRow) { r.HardwareTarget = "esp32c3" }), 0},
		"same marker":                     {release(func(r *FirmwareReleaseRow) { r.TrustAnchorMarker = needsApprovalOldMarker }), 0},
		"no marker reported":              {report(func(r *FirmwareStatusRow) { r.TrustAnchorMarker = nil }), 0},
		"no hardware target reported":     {report(func(r *FirmwareStatusRow) { r.HardwareTarget = nil }), 0},
		"never reported":                  {func(r *fakeRepository) { delete(r.firmwareReports, approveBoardID) }, 0},
		"not newer than anti-rollback mark": {report(func(r *FirmwareStatusRow) {
			mark := int64(5)
			r.AntiRollbackMark = &mark
		}), 0},
		"newest mismatching release wins": {func(r *fakeRepository) {
			needsApprovalAddRelease(r, 8, 8, "esp32", needsApprovalNewMarker)
		}, 8},
		"newer matching release does not hide an older mismatch": {func(r *fakeRepository) {
			needsApprovalAddRelease(r, 8, 8, "esp32", needsApprovalOldMarker)
		}, 5},
		"newest approved, older not offered instead": {func(r *fakeRepository) {
			needsApprovalAddRelease(r, 8, 8, "esp32", needsApprovalNewMarker)
			approval("pending", 8)(r)
		}, 0},
		"release newer than the approved one": {func(r *fakeRepository) {
			needsApprovalAddRelease(r, 8, 8, "esp32", needsApprovalNewMarker)
			approval("pending", approveReleaseID)(r)
		}, 8},
	} {
		t.Run(name, func(t *testing.T) {
			repo, srv := needsApprovalFixture()
			tc.mutate(repo)
			assert.Equal(t, tc.want, needsApprovalOffered(t, srv))
		})
	}
}

func TestNeedsFirmwareApproval_ApprovingClearsNotice(t *testing.T) {
	_, srv := needsApprovalFixture()
	require.EqualValues(t, 5, needsApprovalOffered(t, srv))
	_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)
	assert.Zero(t, needsApprovalOffered(t, srv))
}

func TestNeedsFirmwareApproval_JudgedPerBoard(t *testing.T) {
	repo, srv := needsApprovalFixture()
	needsApprovalAddRelease(repo, 20, 20, "esp32c3", needsApprovalNewMarker)
	add := func(id int64, target, marker string) {
		repo.owners[id] = 1
		repo.boardsWithState = append(repo.boardsWithState,
			BoardWithReadingRow{BoardID: id, Owner: &OwnerRow{LeafLabUserID: 1}})
		repo.firmwareReports[id] = FirmwareStatusRow{HardwareTarget: &target, TrustAnchorMarker: &marker}
	}
	add(101, "esp32", needsApprovalNewMarker)
	add(102, "esp32c3", needsApprovalOldMarker)
	add(103, "esp32", needsApprovalOldMarker)
	repo.approvals = []FirmwareApprovalRow{{BoardID: 103, ReleaseID: approveReleaseID, State: "pending"}}

	got := map[int64]bool{}
	for _, b := range needsApprovalList(t, srv, claimsCtx("owner")) {
		got[b.GetBoardId()] = b.GetNeedsFirmwareApproval()
	}
	assert.Equal(t, map[int64]bool{100: true, 101: false, 102: true, 103: false}, got)
}

func TestNeedsFirmwareApproval_OwnerOnly(t *testing.T) {
	_, srv := needsApprovalFixture()
	for name, ctx := range map[string]context.Context{
		"another user": claimsCtx("other"),
		"admin":        claimsCtx("admin"),
		"unknown user": claimsCtx("nobody"),
	} {
		assert.Empty(t, needsApprovalList(t, srv, ctx), name)
	}
	for _, subject := range []string{"other", "admin"} {
		_, err := srv.GetBoardFirmwareStatus(claimsCtx(subject), &pb.GetBoardFirmwareStatusRequest{BoardId: approveBoardID})
		assert.Equal(t, codes.NotFound, status.Code(err), subject)
	}
}

// needsApprovalBrokenRepo fails one of the lookups the notice depends on.
type needsApprovalBrokenRepo struct {
	*fakeRepository
	broken string
}

var errNeedsApprovalLookup = errors.New("lookup down")

func (r needsApprovalBrokenRepo) ListLatestFirmwareReports(ctx context.Context, ids []int64) (map[int64]FirmwareStatusRow, error) {
	if r.broken == "reports" {
		return nil, errNeedsApprovalLookup
	}
	return r.fakeRepository.ListLatestFirmwareReports(ctx, ids)
}

func (r needsApprovalBrokenRepo) ListPublishedFirmwareReleases(ctx context.Context, target string, promotedOnly bool) ([]FirmwareReleaseRow, error) {
	if r.broken == "releases" {
		return nil, errNeedsApprovalLookup
	}
	return r.fakeRepository.ListPublishedFirmwareReleases(ctx, target, promotedOnly)
}

func (r needsApprovalBrokenRepo) ListFirmwareApprovalsInEffect(ctx context.Context, ids []int64) ([]FirmwareApprovalRow, error) {
	if r.broken == "approvals" {
		return nil, errNeedsApprovalLookup
	}
	return r.fakeRepository.ListFirmwareApprovalsInEffect(ctx, ids)
}

func TestNeedsFirmwareApproval_LookupFailureStillListsBoards(t *testing.T) {
	for _, broken := range []string{"reports", "releases", "approvals"} {
		t.Run(broken, func(t *testing.T) {
			repo, srv := needsApprovalFixture()
			srv.repo = needsApprovalBrokenRepo{repo, broken}
			boards := needsApprovalList(t, srv, claimsCtx("owner"))
			require.Len(t, boards, 1)
			assert.Equal(t, "leaflab-aa", boards[0].GetDeviceId())
			assert.True(t, boards[0].GetOwnedByCaller())
			assert.False(t, boards[0].GetNeedsFirmwareApproval())
		})
	}
}

// A report from before the current ownership does not flag the board, and an
// earlier owner's installed approval does not hide the notice.
func TestNeedsFirmwareApproval_OwnershipWindow(t *testing.T) {
	repo, srv := needsApprovalFixture()
	setFirmwareWindow(repo, firmwareWindowStart.Add(-time.Hour), true)
	assert.Zero(t, needsApprovalOffered(t, srv), "old report")

	setFirmwareWindow(repo, firmwareWindowStart.Add(time.Hour), true)
	repo.approvals = []FirmwareApprovalRow{{
		BoardID: approveBoardID, ReleaseID: approveReleaseID, State: "installed",
		ApprovedAt: firmwareWindowStart.Add(-time.Hour),
	}}
	assert.EqualValues(t, 5, needsApprovalOffered(t, srv), "earlier owner's approval")
}
