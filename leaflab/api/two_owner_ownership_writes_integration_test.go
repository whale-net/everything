//go:build integration

package main

// Two-owner cases for the "ownership-write" access group: enrolment and repair
// codes, dev uploads and offers, release approval, ownership handover, release,
// time zone, and the release-job firmware calls. Expectations follow the access
// inventory (NFR 7b8eb3b6) and the release-job row of NFR 54209eca.

import (
	"context"
	"crypto/ecdsa"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func init() {
	twoOwnerCases["CreateEnrolmentCode"] = twoOwnerOwnershipCreateEnrolmentCode
	twoOwnerCases["CreateRepairCode"] = twoOwnerOwnershipCreateRepairCode
	twoOwnerCases["RequestDevUpload"] = twoOwnerOwnershipRequestDevUpload
	twoOwnerCases["QueueDevOffer"] = twoOwnerOwnershipQueueDevOffer
	twoOwnerCases["ApproveRelease"] = twoOwnerOwnershipApproveRelease
	twoOwnerCases["ReleaseBoard"] = twoOwnerOwnershipReleaseBoard
	twoOwnerCases["ReassignBoardOwner"] = twoOwnerOwnershipReassignBoardOwner
	twoOwnerCases["ClearBoardOwner"] = twoOwnerOwnershipClearBoardOwner
	twoOwnerCases["SetUserTimeZone"] = twoOwnerOwnershipSetUserTimeZone
	twoOwnerCases["ImportFirmwareRelease"] = twoOwnerOwnershipImportFirmwareRelease
	twoOwnerCases["WithdrawFirmwareRelease"] = twoOwnerOwnershipWithdrawFirmwareRelease
}

const (
	// twoOwnerOwnershipReleaseClient matches the azp of fwrelCI, the release CI identity.
	twoOwnerOwnershipReleaseClient = "release-ci"
	twoOwnerOwnershipNamed         = "two-owner-a-named"
	twoOwnerOwnershipSHA           = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// twoOwnerOwnershipExec runs one write the case needs in place before a call.
func twoOwnerOwnershipExec(t *testing.T, f *twoOwnerFixture, sql string, args ...any) {
	t.Helper()
	_, err := f.pool.Exec(f.ctx, sql, args...)
	require.NoError(t, err)
}

// twoOwnerOwnershipName returns boardID's name column (nil when unnamed).
func twoOwnerOwnershipName(t *testing.T, f *twoOwnerFixture, boardID int64) *string {
	t.Helper()
	var name *string
	require.NoError(t, f.pool.QueryRow(f.ctx, `SELECT name FROM board WHERE board_id = $1`, boardID).Scan(&name))
	return name
}

// twoOwnerOwnershipPoints counts the readings c can see for sensorID over the last back.
func twoOwnerOwnershipPoints(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, sensorID int64, back time.Duration) int {
	t.Helper()
	now := time.Now()
	resp, err := f.client.GetSensorReadingHistory(f.as(c), &pb.GetSensorReadingHistoryRequest{SensorId: sensorID,
		From: timestamppb.New(now.Add(-back)), To: timestamppb.New(now.Add(time.Hour))})
	require.NoError(t, err)
	return len(resp.GetPoints())
}

// twoOwnerOwnershipReport records a firmware report of build on boardID at reportedAt.
func twoOwnerOwnershipReport(t *testing.T, f *twoOwnerFixture, boardID int64, reportedAt time.Time, build int64) {
	t.Helper()
	twoOwnerOwnershipExec(t, f, `INSERT INTO board_firmware_report
		(board_id, reported_at, running_build, hardware_target, login_kind)
		VALUES ($1, $2, $3, 'esp32', 'own')`, boardID, reportedAt, build)
}

// twoOwnerOwnershipReleaseClientConn dials a second server on the fixture's API
// whose auth stand-in signs every call in as the release CI service account.
func twoOwnerOwnershipReleaseClientConn(t *testing.T, f *twoOwnerFixture) pb.LeafLabAPIClient {
	t.Helper()
	auth := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx = grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "ci-sub",
			ClientID: twoOwnerOwnershipReleaseClient, IsServiceAccount: true, Roles: []string{firmwarePublisherRole}})
		return handler(ctx, req)
	}
	grpcSrv := newGRPCServer(f.server, auth, nil, f.tokens, twoOwnerGrantClient,
		[]string{twoOwnerUIClient, twoOwnerOwnershipReleaseClient})
	lis := bufconn.Listen(1 << 20)
	go func() { _ = grpcSrv.Serve(lis) }()
	t.Cleanup(grpcSrv.Stop)
	conn, err := grpc.NewClient("passthrough:///two-owner-release",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewLeafLabAPIClient(conn)
}

// twoOwnerOwnershipWireReleases enables the release RPCs against an App
// Registry fake holding build 9, signed by a fresh release key.
func twoOwnerOwnershipWireReleases(t *testing.T, f *twoOwnerFixture) {
	t.Helper()
	key := fwrelKey(t)
	reg := &fwrelRegistry{builds: map[int64]registryFirmware{9: fwrelImage(t, key, 9)}}
	f.server.WithFirmwareReleases(&firmwareReleaseDeps{store: f.repo, registry: reg,
		images: &fwrelImages{}, prodKeys: []*ecdsa.PublicKey{&key.PublicKey}})
}

// twoOwnerOwnershipUnownedTries are the callers an admin-only write refuses on
// any board: every non-admin sign-in, token, agent and grant.
func twoOwnerOwnershipUnownedTries(f *twoOwnerFixture) []twoOwnerBoardWriteTry {
	return []twoOwnerBoardWriteTry{
		{"ownerA", f.ownerA, codes.PermissionDenied},
		{"ownerB", f.ownerB, codes.PermissionDenied},
		{"noRow", f.noRow, codes.PermissionDenied},
		{"grantA", f.grantA, codes.PermissionDenied},
		{"tokenRead", f.tokenReadA, codes.PermissionDenied},
		{"tokenChange", f.tokenChangeA, codes.PermissionDenied},
		{"agentA", f.agentA, codes.PermissionDenied},
	}
}

func twoOwnerOwnershipCreateEnrolmentCode(t *testing.T, f *twoOwnerFixture) {
	create := func(ctx context.Context) error {
		_, err := f.client.CreateEnrolmentCode(ctx, &pb.CreateEnrolmentCodeRequest{})
		return err
	}

	twoOwnerBoardWriteRefused(t, f, "noRow", f.noRow, codes.PermissionDenied, create)
	twoOwnerBoardWriteRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, create)
	twoOwnerBoardWriteRefused(t, f, "tokenRead", f.tokenReadA, codes.PermissionDenied, create)
	twoOwnerBoardWriteRefused(t, f, "agentA", f.agentA, codes.PermissionDenied, create)
	// Any signed-in user with a row may issue one, including a token with change access.
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, create)
	twoOwnerBoardWriteAllowed(t, f, "ownerB", f.ownerB, create)
	twoOwnerBoardWriteAllowed(t, f, "admin", f.admin, create)
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, create)
}

func twoOwnerOwnershipCreateRepairCode(t *testing.T, f *twoOwnerFixture) {
	repair := func(boardID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: boardID})
			return err
		}
	}

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), repair(f.boardA))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, repair(f.boardB))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, repair(f.boardA))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, repair(f.boardA))
}

func twoOwnerOwnershipRequestDevUpload(t *testing.T, f *twoOwnerFixture) {
	upload := func(boardID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.RequestDevUpload(ctx, &pb.RequestDevUploadRequest{BoardId: boardID, Build: 100, Size: 10})
			return err
		}
	}

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), upload(f.boardA))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, upload(f.boardB))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, upload(f.boardA))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, upload(f.boardA))
}

func twoOwnerOwnershipQueueDevOffer(t *testing.T, f *twoOwnerFixture) {
	offer := func(boardID, build int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.QueueDevOffer(ctx, &pb.QueueDevOfferRequest{BoardId: boardID,
				Build: build, Size: 10, Sha256: twoOwnerOwnershipSHA})
			return err
		}
	}

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), offer(f.boardA, 100))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, offer(f.boardB, 100))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, offer(f.boardA, 100))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, offer(f.boardA, 101))
}

func twoOwnerOwnershipApproveRelease(t *testing.T, f *twoOwnerFixture) {
	approve := func(boardID, releaseID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.ApproveRelease(ctx, &pb.ApproveReleaseRequest{BoardId: boardID, ReleaseId: releaseID})
			return err
		}
	}
	release := releaseTestInsert(t, f.repo, 5, "esp32")

	// No credential may approve, and a non-owner is refused before the report check.
	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), approve(f.boardA, release.ReleaseID))
	twoOwnerBoardWriteRefused(t, f, "tokenChange on own board", f.tokenChangeA, codes.PermissionDenied,
		approve(f.boardA, release.ReleaseID))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, approve(f.boardB, release.ReleaseID))
	twoOwnerBoardWriteRefused(t, f, "ownerA, no report yet", f.ownerA, codes.FailedPrecondition,
		approve(f.boardA, release.ReleaseID))
	twoOwnerOwnershipReport(t, f, f.boardA, time.Now(), 4)
	twoOwnerBoardWriteAllowed(t, f, "ownerA, own report", f.ownerA, approve(f.boardA, release.ReleaseID))

	// On the handed-over board, ownerA's old report does not count for ownerB.
	twoOwnerOwnershipReport(t, f, f.boardHanded, time.Now().Add(-time.Hour), 4)
	twoOwnerBoardWriteRefused(t, f, "ownerB, only an earlier owner's report", f.ownerB, codes.FailedPrecondition,
		approve(f.boardHanded, release.ReleaseID))
	twoOwnerOwnershipReport(t, f, f.boardHanded, time.Now(), 4)
	twoOwnerBoardWriteAllowed(t, f, "ownerB, own report", f.ownerB, approve(f.boardHanded, release.ReleaseID))
	twoOwnerBoardWriteRefused(t, f, "ownerA after handover", f.ownerA, codes.PermissionDenied,
		approve(f.boardHanded, release.ReleaseID))
}

func twoOwnerOwnershipReleaseBoard(t *testing.T, f *twoOwnerFixture) {
	release := func(ctx context.Context) error {
		_, err := f.client.ReleaseBoard(ctx, &pb.ReleaseBoardRequest{BoardId: f.boardA})
		return err
	}
	notebookRaw, _, err := f.tokens.MintNamed(f.ctx, f.ownerA.sub, "a-notebook")
	require.NoError(t, err)
	notebook := twoOwnerCaller{bearer: notebookRaw}
	twoOwnerOwnershipExec(t, f, `UPDATE board SET name = $2 WHERE board_id = $1`, f.boardA, twoOwnerOwnershipNamed)

	// No credential or grant releases a board, even the owner's own.
	twoOwnerBoardWriteRefuseAll(t, f, []twoOwnerBoardWriteTry{
		{"ownerB", f.ownerB, codes.PermissionDenied},
		{"admin", f.admin, codes.PermissionDenied},
		{"noRow", f.noRow, codes.PermissionDenied},
		{"grantA (owner's sign-in via grant)", f.grantA, codes.PermissionDenied},
		{"tokenRead", f.tokenReadA, codes.PermissionDenied},
		{"tokenChange", f.tokenChangeA, codes.PermissionDenied},
		{"agentA", f.agentA, codes.PermissionDenied},
		{"notebookA", notebook, codes.PermissionDenied},
	}, release)
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, release)
	// Release opens no ownership, so the board keeps its name.
	require.NotNil(t, twoOwnerOwnershipName(t, f, f.boardA))
	require.Equal(t, twoOwnerOwnershipNamed, *twoOwnerOwnershipName(t, f, f.boardA))
}

func twoOwnerOwnershipReassignBoardOwner(t *testing.T, f *twoOwnerFixture) {
	reassign := func(boardID, newOwnerID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.ReassignBoardOwner(ctx, &pb.ReassignBoardOwnerRequest{BoardId: boardID,
				NewOwnerLeaflabUserId: newOwnerID})
			return err
		}
	}
	toB := reassign(f.boardA, f.ownerBID)
	twoOwnerOwnershipExec(t, f, `UPDATE board SET name = $2 WHERE board_id = $1`, f.boardA, twoOwnerOwnershipNamed)

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerOwnershipUnownedTries(f), toB)
	twoOwnerBoardWriteRefused(t, f, "admin to current owner", f.admin, codes.FailedPrecondition,
		reassign(f.boardA, f.ownerAID))
	twoOwnerBoardWriteRefused(t, f, "admin to unknown user", f.admin, codes.NotFound,
		reassign(f.boardA, f.ownerBID+1000000))

	// The fixture's hour-old reading predates ownerA's ownership, so only this one is visible to it.
	seedReading(t, f.pool, f.sensorA, time.Now(), true)
	require.Equal(t, 1, twoOwnerOwnershipPoints(t, f, f.ownerA, f.sensorA, 2*time.Hour),
		"ownerA sees its reading recorded in its ownership before the handover")
	twoOwnerBoardWriteAllowed(t, f, "admin", f.admin, toB)
	require.Nil(t, twoOwnerOwnershipName(t, f, f.boardA), "reassign clears the board name")
	require.Zero(t, twoOwnerOwnershipPoints(t, f, f.ownerB, f.sensorA, 2*time.Hour),
		"new owner sees no reading from before its ownership")
	seedReading(t, f.pool, f.sensorA, time.Now().Add(time.Second), true)
	require.Equal(t, 1, twoOwnerOwnershipPoints(t, f, f.ownerB, f.sensorA, 2*time.Hour),
		"new owner sees a reading from its own ownership")

	// Handing the board back to an earlier owner hides that owner's earlier readings too.
	twoOwnerBoardWriteAllowed(t, f, "admin back to ownerA", f.admin, reassign(f.boardHanded, f.ownerAID))
	require.Zero(t, twoOwnerOwnershipPoints(t, f, f.ownerA, f.sensorHanded, 72*time.Hour),
		"same user regaining the board does not see its earlier readings")
	seedReading(t, f.pool, f.sensorHanded, time.Now().Add(time.Second), true)
	require.Equal(t, 1, twoOwnerOwnershipPoints(t, f, f.ownerA, f.sensorHanded, 72*time.Hour))
}

func twoOwnerOwnershipClearBoardOwner(t *testing.T, f *twoOwnerFixture) {
	clear := func(boardID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.ClearBoardOwner(ctx, &pb.ClearBoardOwnerRequest{BoardId: boardID})
			return err
		}
	}
	twoOwnerOwnershipExec(t, f, `UPDATE board SET name = $2 WHERE board_id = $1`, f.boardA, twoOwnerOwnershipNamed)

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerOwnershipUnownedTries(f), clear(f.boardA))
	twoOwnerBoardWriteAllowed(t, f, "admin", f.admin, clear(f.boardA))
	// Clearing opens no ownership, so the board keeps its name.
	require.NotNil(t, twoOwnerOwnershipName(t, f, f.boardA))
	require.Equal(t, twoOwnerOwnershipNamed, *twoOwnerOwnershipName(t, f, f.boardA))
	twoOwnerBoardWriteRefused(t, f, "admin on an unowned board", f.admin, codes.FailedPrecondition, clear(f.boardA))
}

func twoOwnerOwnershipSetUserTimeZone(t *testing.T, f *twoOwnerFixture) {
	set := func(c twoOwnerCaller, zone string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.SetUserTimeZone(f.as(c), &pb.SetUserTimeZoneRequest{TimeZone: zone})
			return err
		}
	}
	// Self only, and no credential or grant may change it.
	twoOwnerBoardWriteRefused(t, f, "noRow", f.noRow, codes.PermissionDenied, set(f.noRow, "Europe/Berlin"))
	twoOwnerBoardWriteRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, set(f.grantA, "Europe/Berlin"))
	twoOwnerBoardWriteRefused(t, f, "tokenRead", f.tokenReadA, codes.PermissionDenied, set(f.tokenReadA, "Europe/Berlin"))
	twoOwnerBoardWriteRefused(t, f, "tokenChange", f.tokenChangeA, codes.PermissionDenied, set(f.tokenChangeA, "Europe/Berlin"))
	twoOwnerBoardWriteRefused(t, f, "agentA", f.agentA, codes.PermissionDenied, set(f.agentA, "Europe/Berlin"))
	twoOwnerBoardWriteRefused(t, f, "ownerA, unknown zone", f.ownerA, codes.InvalidArgument, set(f.ownerA, "Local"))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, set(f.ownerA, "Europe/Berlin"))
	twoOwnerBoardWriteAllowed(t, f, "ownerB", f.ownerB, set(f.ownerB, "America/New_York"))
}

func twoOwnerOwnershipImportFirmwareRelease(t *testing.T, f *twoOwnerFixture) {
	twoOwnerOwnershipWireReleases(t, f)
	importBuild := func(client pb.LeafLabAPIClient) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := client.ImportFirmwareRelease(ctx, &pb.ImportFirmwareReleaseRequest{BuildNumber: 9})
			return err
		}
	}

	// Only the release CI identity imports; every user, token, agent and grant is refused.
	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerOwnershipUnownedTries(f), importBuild(f.client))
	// The release client's auth stand-in ignores the caller, so the zero caller is unused.
	twoOwnerBoardWriteAllowed(t, f, "release CI", twoOwnerCaller{}, importBuild(twoOwnerOwnershipReleaseClientConn(t, f)))
}

func twoOwnerOwnershipWithdrawFirmwareRelease(t *testing.T, f *twoOwnerFixture) {
	twoOwnerOwnershipWireReleases(t, f)
	adminRelease := releaseTestInsert(t, f.repo, 5, "esp32")
	ciRelease := releaseTestInsert(t, f.repo, 6, "esp32")
	withdraw := func(client pb.LeafLabAPIClient, releaseID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := client.WithdrawFirmwareRelease(ctx, &pb.WithdrawFirmwareReleaseRequest{ReleaseId: releaseID,
				Reason: "bad build"})
			return err
		}
	}

	// Admin or release CI only; no credential or grant withdraws.
	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerOwnershipUnownedTries(f), withdraw(f.client, adminRelease.ReleaseID))
	twoOwnerBoardWriteAllowed(t, f, "admin", f.admin, withdraw(f.client, adminRelease.ReleaseID))
	twoOwnerBoardWriteAllowed(t, f, "release CI", twoOwnerCaller{},
		withdraw(twoOwnerOwnershipReleaseClientConn(t, f), ciRelease.ReleaseID))
}
