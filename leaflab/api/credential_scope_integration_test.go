//go:build integration

// What a credential with change access can change, through the real auth
// interceptor, handlers, token store and schema.
//
//	bazel test //leaflab/api:api_integration_test --test_arg=-test.run=TestCredentialScope --test_output=all
package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
)

const credentialScopePrefix = "/leaflab.api.v1.LeafLabAPI/"

// credentialScopeEffects counts what a handler sends outside the database.
type credentialScopeEffects struct{ published, presigned int }

func (e *credentialScopeEffects) Publish(context.Context, string, string, interface{}) error {
	e.published++
	return nil
}

func (e *credentialScopeEffects) PresignPut(context.Context, string, time.Duration) (string, error) {
	e.presigned++
	return "https://upload.invalid/dev", nil
}

// credentialScopeSnapshot is every row of every table except the credentials
// themselves.
func credentialScopeSnapshot(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	ctx := context.Background()
	rows, err := pool.Query(ctx, `
		SELECT table_name::text FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE' AND table_name <> $1`, apitoken.TableName)
	require.NoError(t, err)
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	require.NotEmpty(t, tables)

	out := make(map[string]string, len(tables))
	for _, table := range tables {
		var dump string
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT COALESCE(string_agg(to_jsonb(x)::text, E'\n' ORDER BY to_jsonb(x)::text), '') FROM `+
				pgx.Identifier{table}.Sanitize()+` x`).Scan(&dump), table)
		out[table] = dump
	}
	return out
}

func TestCredentialScope_EveryWriteRPC(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)
	effects := &credentialScopeEffects{}
	srv := NewLeafLabAPIServer(repo, effects, slog.Default()).WithDevUploads(effects)
	interceptor := selectiveUnaryInterceptor(nil, store)

	mint := func(sub string) (int64, string) {
		id := seedLeafLabUser(t, pool, sub)
		raw, _, err := store.MintTokensPage(ctx, sub, sub, true)
		require.NoError(t, err)
		return id, raw
	}
	ownerID, owner := mint("scope-owner")
	_, stranger := mint("scope-stranger")
	adminID, admin := mint("scope-admin")
	boardRegionGrantAdmin(t, pool, adminID)

	boardID := seedBoard(t, pool, "dev-scope")
	openBoardOwnerHistory(t, pool, boardID, ownerID)
	sensorID := seedSensor(t, pool, boardID, seedSensorType(t, pool, "temperature"), "scope-probe")
	regionID, err := repo.CreateRegion(ctx, "scope-bed", nil, ownerID)
	require.NoError(t, err)
	parentID, err := repo.CreateRegion(ctx, "scope-house", nil, ownerID)
	require.NoError(t, err)

	invoke := func(raw, method string, call func(context.Context) (any, error)) error {
		_, err := interceptor(
			metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+raw)), nil,
			&grpc.UnaryServerInfo{FullMethod: credentialScopePrefix + method},
			func(ctx context.Context, _ any) (any, error) { return call(ctx) })
		return err
	}
	assertRefused := func(t *testing.T, raw, method, why string, call func(context.Context) (any, error)) {
		t.Helper()
		before, sent := credentialScopeSnapshot(t, pool), *effects
		err := invoke(raw, method, call)
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", method, err)
		assert.Contains(t, status.Convert(err).Message(), why, method)
		assert.Equal(t, before, credentialScopeSnapshot(t, pool), "%s: database changed on refusal", method)
		assert.Equal(t, sent, *effects, "%s: published or presigned on refusal", method)
	}
	// assertInvisible: a region the caller does not own answers NotFound, the
	// same as an unknown id, and changes nothing (FR 5b4bd98a, 3920b43f).
	assertInvisible := func(t *testing.T, raw, method string, call func(context.Context) (any, error)) {
		t.Helper()
		before, sent := credentialScopeSnapshot(t, pool), *effects
		err := invoke(raw, method, call)
		assert.Equal(t, codes.NotFound, status.Code(err), "%s: %v", method, err)
		assert.Equal(t, before, credentialScopeSnapshot(t, pool), "%s: database changed on refusal", method)
		assert.Equal(t, sent, *effects, "%s: published or presigned on refusal", method)
	}
	assertAllowed := func(t *testing.T, raw, method string, call func(context.Context) (any, error)) {
		t.Helper()
		before, sent := credentialScopeSnapshot(t, pool), *effects
		require.NoError(t, invoke(raw, method, call), method)
		changed := sent != *effects || !assert.ObjectsAreEqual(before, credentialScopeSnapshot(t, pool))
		assert.True(t, changed, "%s: allowed call had no effect", method)
	}

	sha := strings.Repeat("a", 64)
	boardWrites := []struct {
		method string
		why    string
		call   func(context.Context) (any, error)
	}{
		{"PushDeviceConfig", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{DeviceId: "dev-scope"})
		}},
		{"RequestDevUpload", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.RequestDevUpload(ctx, &pb.RequestDevUploadRequest{BoardId: boardID, Build: 7, Size: 1})
		}},
		{"QueueDevOffer", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.QueueDevOffer(ctx, &pb.QueueDevOfferRequest{BoardId: boardID, Build: 7, Size: 1, Sha256: sha})
		}},
		{"RenameBoard", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: boardID, Name: "scope-renamed"})
		}},
		{"RenameSensor", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.RenameSensor(ctx, &pb.RenameSensorRequest{SensorId: sensorID, Name: "scope-probe-2"})
		}},
		{"RetireSensor", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.RetireSensor(ctx, &pb.RetireSensorRequest{SensorId: sensorID})
		}},
		{"PlaceSensor", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: sensorID, RegionId: regionID})
		}},
		{"SetBoardRegion", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: boardID, RegionId: &regionID})
		}},
		{"CreateRepairCode", "does not own this board", func(ctx context.Context) (any, error) {
			return srv.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: boardID})
		}},
	}
	covered := map[string]bool{}
	for _, w := range boardWrites {
		covered[w.method] = true
		t.Run(w.method, func(t *testing.T) {
			assertRefused(t, stranger, w.method, w.why, w.call)
			// The admin role does not extend a credential to another's board.
			assertRefused(t, admin, w.method, w.why, w.call)
			assertAllowed(t, owner, w.method, w.call)
		})
	}

	locationWrites := []struct {
		method           string
		asOwner, asAdmin func(context.Context) (any, error)
	}{
		{"RenameRegion",
			func(ctx context.Context) (any, error) {
				return srv.RenameRegion(ctx, &pb.RenameRegionRequest{RegionId: regionID, Name: "scope-by-owner"})
			},
			func(ctx context.Context) (any, error) {
				return srv.RenameRegion(ctx, &pb.RenameRegionRequest{RegionId: regionID, Name: "scope-by-admin"})
			}},
		{"ReparentRegion",
			func(ctx context.Context) (any, error) {
				return srv.ReparentRegion(ctx, &pb.ReparentRegionRequest{RegionId: regionID, ParentRegionId: parentID})
			},
			func(ctx context.Context) (any, error) {
				return srv.ReparentRegion(ctx, &pb.ReparentRegionRequest{RegionId: regionID})
			}},
	}
	for _, w := range locationWrites {
		covered[w.method] = true
		t.Run(w.method, func(t *testing.T) {
			assertInvisible(t, stranger, w.method, w.asOwner)
			assertAllowed(t, owner, w.method, w.asOwner)
			// No admin bypass on locations (FR 3920b43f).
			assertInvisible(t, admin, w.method, w.asAdmin)
		})
	}

	// Anyone may create a location, which they then own.
	covered["CreateRegion"] = true
	t.Run("CreateRegion", func(t *testing.T) {
		for _, raw := range []string{owner, stranger, admin} {
			assertAllowed(t, raw, "CreateRegion", func(ctx context.Context) (any, error) {
				return srv.CreateRegion(ctx, &pb.CreateRegionRequest{Name: "scope-new"})
			})
		}
	})

	// Anyone may request an enrolment code, for a board of their own.
	covered["CreateEnrolmentCode"] = true
	t.Run("CreateEnrolmentCode", func(t *testing.T) {
		for _, raw := range []string{owner, stranger, admin} {
			assertAllowed(t, raw, "CreateEnrolmentCode", func(ctx context.Context) (any, error) {
				return srv.CreateEnrolmentCode(ctx, &pb.CreateEnrolmentCodeRequest{})
			})
		}
	})

	// Board actions that change nothing yet: the owner gets past the board check
	// to the refusal of these empty requests.
	pendingBoardWrites := []struct {
		method string
		call   func(context.Context) (any, error)
	}{
		{"AddSensorChip", func(ctx context.Context) (any, error) {
			return srv.AddSensorChip(ctx, &pb.AddSensorChipRequest{BoardId: boardID})
		}},
		{"RewireChip", func(ctx context.Context) (any, error) {
			return srv.RewireChip(ctx, &pb.RewireChipRequest{SensorId: sensorID})
		}},
	}
	for _, w := range pendingBoardWrites {
		covered[w.method] = true
		t.Run(w.method, func(t *testing.T) {
			assertRefused(t, stranger, w.method, "does not own this board", w.call)
			assertRefused(t, admin, w.method, "does not own this board", w.call)
			before := credentialScopeSnapshot(t, pool)
			assert.Equal(t, codes.InvalidArgument, status.Code(invoke(owner, w.method, w.call)))
			assert.Equal(t, before, credentialScopeSnapshot(t, pool))
		})
	}

	// Refused to every credential: the admin holds the role and the owner the
	// board, so neither right is what is missing.
	const notAccepted = "does not accept API tokens or agent credentials"
	refused := []struct {
		method string
		why    string
		call   func(context.Context) (any, error)
	}{
		{"ReassignBoardOwner", "reassign a board's owner", func(ctx context.Context) (any, error) {
			return srv.ReassignBoardOwner(ctx, &pb.ReassignBoardOwnerRequest{BoardId: boardID, NewOwnerLeaflabUserId: adminID})
		}},
		{"ClearBoardOwner", "clear a board's owner", func(ctx context.Context) (any, error) {
			return srv.ClearBoardOwner(ctx, &pb.ClearBoardOwnerRequest{BoardId: boardID})
		}},
		{"ImportFirmwareRelease", "import firmware", func(ctx context.Context) (any, error) {
			return srv.ImportFirmwareRelease(ctx, &pb.ImportFirmwareReleaseRequest{BuildNumber: 7})
		}},
		{"WithdrawFirmwareRelease", "withdraw firmware", func(ctx context.Context) (any, error) {
			return srv.WithdrawFirmwareRelease(ctx, &pb.WithdrawFirmwareReleaseRequest{})
		}},
		{"ApproveRelease", "approve firmware", func(ctx context.Context) (any, error) {
			return srv.ApproveRelease(ctx, &pb.ApproveReleaseRequest{BoardId: boardID, ReleaseId: 1})
		}},
		{"ReleaseBoard", "release a board", func(ctx context.Context) (any, error) {
			return srv.ReleaseBoard(ctx, &pb.ReleaseBoardRequest{BoardId: boardID})
		}},
		{"ShareBoard", "share a board", func(ctx context.Context) (any, error) {
			return srv.ShareBoard(ctx, &pb.ShareBoardRequest{BoardId: boardID, RecipientEmail: "friend@example.com"})
		}},
		{"EndBoardShare", "end a board share", func(ctx context.Context) (any, error) {
			return srv.EndBoardShare(ctx, &pb.EndBoardShareRequest{BoardShareId: 1})
		}},
		{"ShareWithHousehold", "share with a household", func(ctx context.Context) (any, error) {
			return srv.ShareWithHousehold(ctx, &pb.ShareWithHouseholdRequest{
				Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: boardID},
			})
		}},
		{"EndHouseholdShare", "end a household share", func(ctx context.Context) (any, error) {
			return srv.EndHouseholdShare(ctx, &pb.EndHouseholdShareRequest{HouseholdShareId: 1})
		}},
		{"StartSupportAccess", "start a support access", func(ctx context.Context) (any, error) {
			return srv.StartSupportAccess(ctx, &pb.StartSupportAccessRequest{TargetUserId: adminID, Reason: "audit"})
		}},
		{"EndSupportAccess", "end a support access", func(ctx context.Context) (any, error) {
			return srv.EndSupportAccess(ctx, &pb.EndSupportAccessRequest{SupportAccessId: 1})
		}},
		{"MarkSupportTrailOpened", "mark a support trail opened", func(ctx context.Context) (any, error) {
			return srv.MarkSupportTrailOpened(ctx, &pb.MarkSupportTrailOpenedRequest{})
		}},
		{"CreateHousehold", "create a household", func(ctx context.Context) (any, error) {
			return srv.CreateHousehold(ctx, &pb.CreateHouseholdRequest{})
		}},
		{"InviteToHousehold", "invite to a household", func(ctx context.Context) (any, error) {
			return srv.InviteToHousehold(ctx, &pb.InviteToHouseholdRequest{RecipientEmail: "friend@example.com"})
		}},
		{"RespondToInvitation", "respond to a household invitation", func(ctx context.Context) (any, error) {
			return srv.RespondToInvitation(ctx, &pb.RespondToInvitationRequest{HouseholdInvitationId: 1, Accept: true})
		}},
		{"RemoveMember", "remove a household member", func(ctx context.Context) (any, error) {
			return srv.RemoveMember(ctx, &pb.RemoveMemberRequest{LeaflabUserId: adminID})
		}},
		{"CancelInvitation", "cancel a household invitation", func(ctx context.Context) (any, error) {
			return srv.CancelInvitation(ctx, &pb.CancelInvitationRequest{HouseholdInvitationId: 1})
		}},
		{"LeaveHousehold", "leave a household", func(ctx context.Context) (any, error) {
			return srv.LeaveHousehold(ctx, &pb.LeaveHouseholdRequest{})
		}},
		{"SetUserTimeZone", notAccepted, func(ctx context.Context) (any, error) {
			return srv.SetUserTimeZone(ctx, &pb.SetUserTimeZoneRequest{TimeZone: "Europe/Paris"})
		}},
		{"SetSetupAgentChanges", notAccepted, func(ctx context.Context) (any, error) {
			return srv.SetSetupAgentChanges(ctx, &pb.SetSetupAgentChangesRequest{Enabled: true})
		}},
		{"ProposeSetupChange", notAccepted, func(ctx context.Context) (any, error) {
			return srv.ProposeSetupChange(ctx, &pb.ProposeSetupChangeRequest{})
		}},
		{"ApproveSetupChange", notAccepted, func(ctx context.Context) (any, error) {
			return srv.ApproveSetupChange(ctx, &pb.ApproveSetupChangeRequest{ProposalId: 1})
		}},
		{"DeclineSetupChange", notAccepted, func(ctx context.Context) (any, error) {
			return srv.DeclineSetupChange(ctx, &pb.DeclineSetupChangeRequest{ProposalId: 1})
		}},
	}
	for _, r := range refused {
		covered[r.method] = true
		t.Run(r.method, func(t *testing.T) {
			assertRefused(t, owner, r.method, r.why, r.call)
			assertRefused(t, admin, r.method, r.why, r.call)
		})
	}

	for method, kind := range methodAccess {
		if kind == accessWrite {
			assert.True(t, covered[strings.TrimPrefix(method, credentialScopePrefix)], "%s has no case", method)
		}
	}
}
