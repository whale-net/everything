//go:build integration

package main

// Shared-content caller matrix: every LeafLabAPI method is called as the
// owner, an active friend, a former grantee and an unrelated user on the same
// two-owner fixture. The method's apiSharedRule drives the assertion, and the
// test fails if a declared method has no matrix probe. Credentials in every
// supported transport are checked separately so API-token, agent-grant and
// notebook callers stay covered.

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/callermatrix"
)

// matrixOwnerMarkers identify ownerA's content. An unrelated, former or
// (unless the rule allows it) friend response must never contain one.
var matrixOwnerMarkers = []string{
	"two-owner-a-board", "a-probe", "two-owner-a-room", "Two Owner A",
	"Matrix Owner A Board", "matrix-shared-type", "matrix-shared-sensor",
	"matrix-change", "Matrix Proposal",
}

type matrixObservation struct {
	text string
	err  error
}

func (o matrixObservation) code() codes.Code {
	if o.err == nil {
		return codes.OK
	}
	return status.Code(o.err)
}

func (o matrixObservation) key() string {
	if o.err != nil {
		return "error:" + o.code().String() + ":" + status.Convert(o.err).Message()
	}
	return "ok:" + o.text
}

type apiMatrixProbe struct {
	setup func(t *testing.T, f *twoOwnerFixture)
	call  func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, includeShared bool) matrixObservation
}

func matrixRender(m proto.Message) string {
	if m == nil {
		return ""
	}
	b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(m)
	if err != nil {
		return fmt.Sprintf("%v", m)
	}
	return string(b)
}

func matrixUnary(m proto.Message, err error) matrixObservation {
	return matrixObservation{text: matrixRender(m), err: err}
}

func matrixCaller(f *twoOwnerFixture, kind callermatrix.CallerKind) twoOwnerCaller {
	switch kind {
	case callermatrix.Owner:
		return f.ownerA
	case callermatrix.HouseholdMember, callermatrix.LocationViewer:
		return f.member
	case callermatrix.Friend:
		return f.friend
	case callermatrix.FormerMember:
		return f.formerMember
	case callermatrix.FormerGrantee:
		return f.former
	case callermatrix.Unrelated:
		return f.ownerB
	}
	panic("unknown caller kind " + string(kind))
}

func matrixContainsMarker(text string) bool {
	for _, m := range matrixOwnerMarkers {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

func matrixLeakCheck(t *testing.T, who, text string) {
	t.Helper()
	for _, m := range matrixOwnerMarkers {
		assert.NotContainsf(t, text, m, "%s sees ownerA content", who)
	}
}

func matrixHasMarker(t *testing.T, who, text string) {
	t.Helper()
	if !matrixContainsMarker(text) {
		t.Fatalf("%s sees no ownerA content in %q", who, text)
	}
}

// matrixProbeFor returns the declared probe for method. Missing or extra
// probes are reported by TestTwoOwner_SharedCallerMatrix.
var apiSharedMatrixProbes = map[string]apiMatrixProbe{
	// current reads
	"ListBoards": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListBoards(f.as(c), &pb.ListBoardsRequest{IncludeShared: shared})
		return matrixUnary(m, err)
	}},
	"ListBoardsWithState": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListBoardsWithState(f.as(c), &pb.ListBoardsWithStateRequest{IncludeShared: shared})
		return matrixUnary(m, err)
	}},
	"GetBoardDetail": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetBoardDetail(f.as(c), &pb.GetBoardDetailRequest{BoardId: f.boardA})
		return matrixUnary(m, err)
	}},
	"ListBoardChanges": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			twoOwnerHistoryExec(t, f, `INSERT INTO board_change_log
				(board_id, changed_at, actor_user_id, change_kind, summary, previous_value, new_value)
				VALUES ($1, NOW(), $2, 'board_rename', 'renamed board from "matrix-old" to "Matrix Owner A Board"',
				        '{"name":"matrix-old"}'::jsonb, '{"name":"Matrix Owner A Board"}'::jsonb)`,
				f.boardA, f.ownerAID)
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.ListBoardChanges(f.as(c), &pb.ListBoardChangesRequest{BoardId: f.boardA})
			return matrixUnary(m, err)
		},
	},
	"ListSensors": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListSensors(f.as(c), &pb.ListSensorsRequest{IncludeShared: shared})
		return matrixUnary(m, err)
	}},
	"ListSensorTypes": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListSensorTypes(f.as(c), &pb.ListSensorTypesRequest{IncludeShared: shared})
		return matrixUnary(m, err)
	}},
	"GetRegionTree": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetRegionTree(f.as(c), &pb.GetRegionTreeRequest{IncludeShared: shared})
		return matrixUnary(m, err)
	}},
	"ListOwnedBoards": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListOwnedBoards(f.as(c), &pb.ListOwnedBoardsRequest{})
		return matrixUnary(m, err)
	}},
	"ListUsers": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListUsers(f.as(c), &pb.ListUsersRequest{})
		return matrixUnary(m, err)
	}},
	"GetUserSettings": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetUserSettings(f.as(c), &pb.GetUserSettingsRequest{})
		return matrixUnary(m, err)
	}},
	"GetSetupAgentSettings": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetSetupAgentSettings(f.as(c), &pb.GetSetupAgentSettingsRequest{})
		return matrixUnary(m, err)
	}},
	"GetSetupChangeProposal": func() apiMatrixProbe {
		var proposalID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				t.Setenv(envSetupAgentChangesEnabled, "true")
				twoOwnerSetupProposalsEnable(t, f, f.ownerA)
				proposalID = twoOwnerSetupProposalCreate(t, f, f.ownerA, f.boardA, "Matrix Proposal")
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.GetSetupChangeProposal(f.as(c), &pb.GetSetupChangeProposalRequest{ProposalId: proposalID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"ListSetupChangeProposals": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListSetupChangeProposals(f.as(c), &pb.ListSetupChangeProposalsRequest{})
		return matrixUnary(m, err)
	}},
	"ListChipTypes": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListChipTypes(f.as(c), &pb.ListChipTypesRequest{})
		return matrixUnary(m, err)
	}},
	"GetBrowserFlashRelease": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetBrowserFlashRelease(f.as(c), &pb.GetBrowserFlashReleaseRequest{ChipType: "esp32", FlashSize: "4MB"})
		return matrixUnary(m, err)
	}},
	"GetBrowserFlashPart": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetBrowserFlashPart(f.as(c), &pb.GetBrowserFlashPartRequest{ReleaseId: 0, PartName: "bootloader"})
		return matrixUnary(m, err)
	}},

	// sharing
	"ShareBoard": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			twoOwnerSharingSetEmail(t, f, f.adminID, "two-owner-admin@example.com", true)
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.ShareBoard(f.as(c), &pb.ShareBoardRequest{BoardId: f.boardA, RecipientEmail: "two-owner-admin@example.com"})
			return matrixUnary(m, err)
		},
	},
	"EndBoardShare": func() apiMatrixProbe {
		var shareID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				twoOwnerSharingSetEmail(t, f, f.adminID, "two-owner-admin@example.com", true)
				shareID = twoOwnerSharingShare(t, f, f.ownerA, f.boardA, "two-owner-admin@example.com")
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.EndBoardShare(f.as(c), &pb.EndBoardShareRequest{BoardShareId: shareID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"ListShares": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListShares(f.as(c), &pb.ListSharesRequest{})
		return matrixUnary(m, err)
	}},

	// household shares (M17-04)
	"ShareWithHousehold": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			twoOwnerHouseholdWebEnv(t, f)
			twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.ShareWithHousehold(f.as(c), &pb.ShareWithHouseholdRequest{
				Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: f.boardA},
			})
			return matrixUnary(m, err)
		},
	},
	"EndHouseholdShare": func() apiMatrixProbe {
		var shareID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				twoOwnerHouseholdWebEnv(t, f)
				householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
				require.NoError(t, f.pool.QueryRow(f.ctx, `
					INSERT INTO household_share
						(household_id, board_id, board_owner_history_id, created_by_leaflab_user_id)
					SELECT $1, boh.board_id, boh.board_owner_history_id, $2
					FROM board_owner_history boh
					WHERE boh.board_id = $3 AND boh.valid_to IS NULL AND boh.leaflab_user_id = $2
					RETURNING household_share_id`, householdID, f.ownerAID, f.boardA).Scan(&shareID))
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.EndHouseholdShare(f.as(c), &pb.EndHouseholdShareRequest{HouseholdShareId: shareID})
				return matrixUnary(m, err)
			},
		}
	}(),

	// households (M17-02)
	"GetHousehold": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetHousehold(f.as(c), &pb.GetHouseholdRequest{})
		return matrixUnary(m, err)
	}},
	"CreateHousehold": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.CreateHousehold(f.as(c), &pb.CreateHouseholdRequest{})
		return matrixUnary(m, err)
	}},
	"InviteToHousehold": func() apiMatrixProbe {
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
				twoOwnerHouseholdSeedEmail(t, f, f.ownerBID, "two-owner-b@example.com", true)
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.InviteToHousehold(f.as(c), &pb.InviteToHouseholdRequest{RecipientEmail: "two-owner-b@example.com"})
				return matrixUnary(m, err)
			},
		}
	}(),
	"RespondToInvitation": func() apiMatrixProbe {
		var invitationID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerBID)
				invitationID = twoOwnerHouseholdSeedInvitation(t, f, householdID, f.ownerAID, f.ownerBID)
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.RespondToInvitation(f.as(c), &pb.RespondToInvitationRequest{
					HouseholdInvitationId: invitationID, Accept: true,
				})
				return matrixUnary(m, err)
			},
		}
	}(),
	"RemoveMember": func() apiMatrixProbe {
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
				twoOwnerHouseholdSeedMember(t, f, householdID, f.ownerBID, f.ownerAID)
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.RemoveMember(f.as(c), &pb.RemoveMemberRequest{LeaflabUserId: f.ownerBID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"CancelInvitation": func() apiMatrixProbe {
		var invitationID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
				invitationID = twoOwnerHouseholdSeedInvitation(t, f, householdID, f.ownerBID, f.ownerAID)
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.CancelInvitation(f.as(c), &pb.CancelInvitationRequest{HouseholdInvitationId: invitationID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"LeaveHousehold": func() apiMatrixProbe {
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
				twoOwnerHouseholdSeedMember(t, f, householdID, f.ownerBID, f.ownerAID)
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.LeaveHousehold(f.as(c), &pb.LeaveHouseholdRequest{})
				return matrixUnary(m, err)
			},
		}
	}(),

	// history reads
	"GetSensorReadingHistory": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		now := time.Now()
		m, err := f.client.GetSensorReadingHistory(f.as(c), &pb.GetSensorReadingHistoryRequest{
			SensorId: f.sensorA, From: timestamppb.New(now.Add(-24 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		})
		return matrixUnary(m, err)
	}},
	"GetDeviceConfig": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			twoOwnerHistoryExec(t, f, `INSERT INTO device_config (board_id, version, config_json, accepted)
				VALUES ($1, 1, '{}', TRUE)`, f.boardA)
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.GetDeviceConfig(f.as(c), &pb.GetDeviceConfigRequest{DeviceId: "two-owner-a-board"})
			if err != nil {
				return matrixObservation{err: err}
			}
			return matrixObservation{text: fmt.Sprintf("found=%v config=%s", m.GetFound(), matrixRender(m.GetConfig()))}
		},
	},
	"QueryReadings": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		now := time.Now()
		m, err := f.client.QueryReadings(f.as(c), &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
			From:   timestamppb.New(now.Add(-24 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
			IncludeShared: shared,
		})
		return matrixUnary(m, err)
	}},
	"ExportReadings": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		now := time.Now()
		req := &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
			From:   timestamppb.New(now.Add(-24 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
			Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: shared,
		}
		stream, err := f.client.ExportReadings(f.as(c), req)
		if err != nil {
			return matrixObservation{err: err}
		}
		var b strings.Builder
		for {
			chunk, err := stream.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				return matrixObservation{text: b.String(), err: err}
			}
			b.WriteString(matrixRender(chunk))
			b.WriteString("\nPAYLOAD:")
			b.Write(chunk.GetPayload())
			b.WriteString("\n")
		}
		return matrixObservation{text: b.String()}
	}},
	"GetSensorWiringHistory": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			start := twoOwnerHistoryOpenedAt(t, f, f.boardA)
			twoOwnerHistoryExec(t, f, `INSERT INTO sensor_hw_history (sensor_id, i2c_address, mux_path, valid_from, valid_to)
				VALUES ($1, 35, '[]', $2, NULL)`, f.sensorA, start.Add(-24*time.Hour))
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.GetSensorWiringHistory(f.as(c), &pb.GetSensorWiringHistoryRequest{SensorId: f.sensorA})
			return matrixUnary(m, err)
		},
	},
	"ListSensorChanges": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			twoOwnerHistorySeedChange(t, f, f.boardA, f.sensorA, f.ownerAID, time.Now(), "matrix-change")
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.ListSensorChanges(f.as(c), &pb.ListSensorChangesRequest{BoardId: f.boardA})
			return matrixUnary(m, err)
		},
	},
	"GetSensorChange": func() apiMatrixProbe {
		var changeID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				changeID = twoOwnerHistorySeedChange(t, f, f.boardA, f.sensorA, f.ownerAID, time.Now(), "matrix-get-change")
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.GetSensorChange(f.as(c), &pb.GetSensorChangeRequest{ChangeId: changeID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"GetBoardSensorTimeline": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetBoardSensorTimeline(f.as(c), &pb.GetBoardSensorTimelineRequest{BoardId: f.boardA})
		return matrixUnary(m, err)
	}},
	"GetBoardFirmwareStatus": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
				VALUES ($1, $2, 5, 'esp32', 'own')`, f.boardA, time.Now())
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.GetBoardFirmwareStatus(f.as(c), &pb.GetBoardFirmwareStatusRequest{BoardId: f.boardA})
			return matrixUnary(m, err)
		},
	},
	"GetBoardFirmwareHistory": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			releaseTestInsert(t, f.repo, 5, "esp32")
			twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
				VALUES ($1, $2, 5, 'esp32', 'own')`, f.boardA, time.Now())
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.GetBoardFirmwareHistory(f.as(c), &pb.GetBoardFirmwareHistoryRequest{BoardId: f.boardA})
			return matrixUnary(m, err)
		},
	},
	"GetEnrolmentCodeStatus": func() apiMatrixProbe {
		var codeID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				require.NoError(t, f.pool.QueryRow(f.ctx, `INSERT INTO enrolment_code
					(code_hash, kind, issuer_leaflab_user_id, expires_at, enrolled_board_id, consumed_at)
					VALUES ('matrix-enrolment-code', 'enrol', $1, NOW() + INTERVAL '1 day', $2, NOW())
					RETURNING enrolment_code_id`, f.ownerAID, f.boardA).Scan(&codeID))
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.GetEnrolmentCodeStatus(f.as(c), &pb.GetEnrolmentCodeStatusRequest{CodeId: codeID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"CheckBrowserFlashBoard": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.CheckBrowserFlashBoard(f.as(c), &pb.CheckBrowserFlashBoardRequest{DeviceId: "two-owner-a-board"})
		return matrixUnary(m, err)
	}},
	"GetBrowserFlashCheckIn": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, login_kind)
				VALUES ($1, $2, 9, 'own')`, f.boardA, time.Now())
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.GetBrowserFlashCheckIn(f.as(c), &pb.GetBrowserFlashCheckInRequest{DeviceId: "two-owner-a-board"})
			return matrixUnary(m, err)
		},
	},

	// board writes
	"PushDeviceConfig": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.PushDeviceConfig(f.as(c), &pb.PushDeviceConfigRequest{DeviceId: "two-owner-a-board"})
		return matrixUnary(m, err)
	}},
	"AddSensorChip": {
		setup: func(t *testing.T, f *twoOwnerFixture) { twoOwnerBoardWriteCatalog(t, f) },
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.AddSensorChip(f.as(c), &pb.AddSensorChipRequest{
				BoardId: f.boardA, ChipType: configpb.ChipType_CHIP_TYPE_BH1750, I2CAddress: 35,
				Sensors: []*pb.ChipSensorName{{Name: "matrix-lux", SensorType: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE}},
			})
			return matrixUnary(m, err)
		},
	},
	"RewireChip": func() apiMatrixProbe {
		var chipSensorID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				twoOwnerBoardWriteCatalog(t, f)
				chipSensorID = twoOwnerBoardWriteChipSensor(t, f, f.boardA, "matrix-lux-chip", 35)
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.RewireChip(f.as(c), &pb.RewireChipRequest{SensorId: chipSensorID, I2CAddress: 92})
				return matrixUnary(m, err)
			},
		}
	}(),
	"RenameSensor": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.RenameSensor(f.as(c), &pb.RenameSensorRequest{SensorId: f.sensorA, Name: "matrix-renamed"})
		return matrixUnary(m, err)
	}},
	"RetireSensor": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.RetireSensor(f.as(c), &pb.RetireSensorRequest{SensorId: f.sensorA})
		return matrixUnary(m, err)
	}},
	"RenameBoard": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.RenameBoard(f.as(c), &pb.RenameBoardRequest{BoardId: f.boardA, Name: "matrix-board"})
		return matrixUnary(m, err)
	}},
	"PlaceSensor": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.PlaceSensor(f.as(c), &pb.PlaceSensorRequest{SensorId: f.sensorA, RegionId: f.regionA})
		return matrixUnary(m, err)
	}},
	"SetBoardRegion": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		region := f.regionA
		m, err := f.client.SetBoardRegion(f.as(c), &pb.SetBoardRegionRequest{BoardId: f.boardA, RegionId: &region})
		return matrixUnary(m, err)
	}},
	"CreateRegion": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.CreateRegion(f.as(c), &pb.CreateRegionRequest{Name: "matrix-region", ParentRegionId: f.regionA})
		return matrixUnary(m, err)
	}},
	"RenameRegion": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.RenameRegion(f.as(c), &pb.RenameRegionRequest{RegionId: f.regionA, Name: "matrix-region-renamed"})
		return matrixUnary(m, err)
	}},
	"ReparentRegion": func() apiMatrixProbe {
		var childRegionID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				id, err := f.repo.CreateRegion(f.ctx, "matrix-child-region", &f.regionA, f.ownerAID)
				require.NoError(t, err)
				childRegionID = id
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.ReparentRegion(f.as(c), &pb.ReparentRegionRequest{RegionId: childRegionID, ParentRegionId: 0})
				return matrixUnary(m, err)
			},
		}
	}(),

	// ownership writes
	"CreateEnrolmentCode": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.CreateEnrolmentCode(f.as(c), &pb.CreateEnrolmentCodeRequest{})
		return matrixUnary(m, err)
	}},
	"CreateRepairCode": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.CreateRepairCode(f.as(c), &pb.CreateRepairCodeRequest{BoardId: f.boardA})
		return matrixUnary(m, err)
	}},
	"RequestDevUpload": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.RequestDevUpload(f.as(c), &pb.RequestDevUploadRequest{BoardId: f.boardA, Build: 100, Size: 10})
		return matrixUnary(m, err)
	}},
	"QueueDevOffer": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.QueueDevOffer(f.as(c), &pb.QueueDevOfferRequest{
			BoardId: f.boardA, Build: 100, Size: 10, Sha256: twoOwnerOwnershipSHA,
		})
		return matrixUnary(m, err)
	}},
	"ApproveRelease": func() apiMatrixProbe {
		var releaseID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				releaseID = releaseTestInsert(t, f.repo, 5, "esp32").ReleaseID
				twoOwnerOwnershipReport(t, f, f.boardA, time.Now(), 4)
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.ApproveRelease(f.as(c), &pb.ApproveReleaseRequest{BoardId: f.boardA, ReleaseId: releaseID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"ReleaseBoard": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ReleaseBoard(f.as(c), &pb.ReleaseBoardRequest{BoardId: f.boardA})
		return matrixUnary(m, err)
	}},
	"ReassignBoardOwner": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ReassignBoardOwner(f.as(c), &pb.ReassignBoardOwnerRequest{BoardId: f.boardA, NewOwnerLeaflabUserId: f.ownerBID})
		return matrixUnary(m, err)
	}},
	"ClearBoardOwner": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ClearBoardOwner(f.as(c), &pb.ClearBoardOwnerRequest{BoardId: f.boardA})
		return matrixUnary(m, err)
	}},
	"SetUserTimeZone": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.SetUserTimeZone(f.as(c), &pb.SetUserTimeZoneRequest{TimeZone: "Europe/Paris"})
		return matrixUnary(m, err)
	}},
	"SetSetupAgentChanges": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.SetSetupAgentChanges(f.as(c), &pb.SetSetupAgentChangesRequest{Enabled: true})
		return matrixUnary(m, err)
	}},
	"ProposeSetupChange": {
		setup: func(t *testing.T, f *twoOwnerFixture) {
			t.Setenv(envSetupAgentChangesEnabled, "true")
			twoOwnerSetupProposalsEnable(t, f, f.ownerA)
		},
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := twoOwnerSetupProposalRenameBoard(f, c, f.boardA, "Matrix Proposed")
			return matrixUnary(m, err)
		},
	},
	"ApproveSetupChange": func() apiMatrixProbe {
		var proposalID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				t.Setenv(envSetupAgentChangesEnabled, "true")
				twoOwnerSetupProposalsEnable(t, f, f.ownerA)
				proposalID = twoOwnerSetupProposalCreate(t, f, f.ownerA, f.boardA, "Matrix Approved")
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.ApproveSetupChange(f.as(c), &pb.ApproveSetupChangeRequest{ProposalId: proposalID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"DeclineSetupChange": func() apiMatrixProbe {
		var proposalID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				t.Setenv(envSetupAgentChangesEnabled, "true")
				twoOwnerSetupProposalsEnable(t, f, f.ownerA)
				proposalID = twoOwnerSetupProposalCreate(t, f, f.ownerA, f.boardA, "Matrix Declined")
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.DeclineSetupChange(f.as(c), &pb.DeclineSetupChangeRequest{ProposalId: proposalID})
				return matrixUnary(m, err)
			},
		}
	}(),
	"ImportFirmwareRelease": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ImportFirmwareRelease(f.as(c), &pb.ImportFirmwareReleaseRequest{BuildNumber: 9})
		return matrixUnary(m, err)
	}},
	"WithdrawFirmwareRelease": func() apiMatrixProbe {
		var releaseID int64
		return apiMatrixProbe{
			setup: func(t *testing.T, f *twoOwnerFixture) {
				releaseID = releaseTestInsert(t, f.repo, 5, "esp32").ReleaseID
			},
			call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
				m, err := f.client.WithdrawFirmwareRelease(f.as(c), &pb.WithdrawFirmwareReleaseRequest{ReleaseId: releaseID, Reason: "matrix"})
				return matrixUnary(m, err)
			},
		}
	}(),

	// support access
	"StartSupportAccess": {
		setup: func(t *testing.T, f *twoOwnerFixture) { twoOwnerSupportAccessWebEnv(t) },
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.StartSupportAccess(f.as(c), &pb.StartSupportAccessRequest{TargetUserId: f.ownerBID, Reason: "matrix"})
			return matrixUnary(m, err)
		},
	},
	"EndSupportAccess": {
		setup: func(t *testing.T, f *twoOwnerFixture) { twoOwnerSupportAccessWebEnv(t) },
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.EndSupportAccess(f.as(c), &pb.EndSupportAccessRequest{SupportAccessId: 1})
			return matrixUnary(m, err)
		},
	},
	"GetActiveSupportAccess": {
		setup: func(t *testing.T, f *twoOwnerFixture) { twoOwnerSupportAccessWebEnv(t) },
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.GetActiveSupportAccess(f.as(c), &pb.GetActiveSupportAccessRequest{})
			return matrixUnary(m, err)
		},
	},
	"FindSupportUsers": {
		setup: func(t *testing.T, f *twoOwnerFixture) { twoOwnerSupportAccessWebEnv(t) },
		call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.FindSupportUsers(f.as(c), &pb.FindSupportUsersRequest{Query: "two-owner"})
			return matrixUnary(m, err)
		},
	},
	"ListSupportTrail": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListSupportTrail(f.as(c), &pb.ListSupportTrailRequest{})
		return matrixUnary(m, err)
	}},
	"GetSupportNotice": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetSupportNotice(f.as(c), &pb.GetSupportNoticeRequest{})
		return matrixUnary(m, err)
	}},
	"MarkSupportTrailOpened": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.MarkSupportTrailOpened(f.as(c), &pb.MarkSupportTrailOpenedRequest{})
		return matrixUnary(m, err)
	}},
}

// TestTwoOwner_SharedCallerMatrix runs every API method as the owner, an
// active friend, a former grantee and an unrelated user and checks the
// declared shared-content rule.
func TestTwoOwner_SharedCallerMatrix(t *testing.T) {
	var uncovered []string
	for name := range apiAccessRules {
		if _, ok := apiSharedMatrixProbes[name]; !ok {
			uncovered = append(uncovered, name)
		}
	}
	sort.Strings(uncovered)
	for _, name := range uncovered {
		t.Errorf("API method %s has no shared-content caller-matrix probe", name)
	}
	for name := range apiSharedMatrixProbes {
		if _, ok := apiAccessRules[name]; !ok {
			t.Errorf("caller-matrix probe %s has no apiAccessRules entry", name)
		}
	}
	if len(uncovered) > 0 {
		t.FailNow()
	}

	names := make([]string, 0, len(apiSharedMatrixProbes))
	for name := range apiSharedMatrixProbes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			f := newTwoOwnerFixture(t)
			matrixSeedFixture(t, f)
			probe := apiSharedMatrixProbes[name]
			if probe.setup != nil {
				probe.setup(t, f)
			}
			rule := apiAccessRules[name].Shared
			results := map[callermatrix.CallerKind]matrixObservation{}
			sharedResults := map[callermatrix.CallerKind]matrixObservation{}
			// Non-owners run before the owner so an owner write cannot hide
			// what a former or unrelated caller sees on the pristine fixture.
			legacyKinds := []callermatrix.CallerKind{
				callermatrix.Friend, callermatrix.FormerGrantee, callermatrix.Unrelated, callermatrix.Owner,
			}
			for _, kind := range legacyKinds {
				c := matrixCaller(f, kind)
				obs := probe.call(t, f, c, false)
				results[kind] = obs
				if rule == apiSharedOptInRead {
					sharedResults[kind] = probe.call(t, f, c, true)
				}
				matrixAssertCaller(t, name, rule, kind, obs, sharedResults[kind])
			}
			switch rule {
			case apiSharedPublic:
				want := results[callermatrix.Owner].key()
				for _, kind := range legacyKinds {
					assert.Equalf(t, want, results[kind].key(), "%s: every caller sees the same public shared catalog", kind)
				}
			case apiSharedRoleOnly:
				want := results[callermatrix.Owner].code()
				for _, kind := range legacyKinds {
					assert.Equalf(t, want, results[kind].code(), "%s: only the caller's own role decides", kind)
				}
			}
		})
	}
}

// matrixCredentialCallers are the credential transports a caller kind can
// present to the API: API-token (token-page), notebook, agent and agent grant.
func matrixCredentialCallers(f *twoOwnerFixture, kind callermatrix.CallerKind) []struct {
	name   string
	caller twoOwnerCaller
} {
	switch kind {
	case callermatrix.Owner:
		return []struct {
			name   string
			caller twoOwnerCaller
		}{
			{"token-page API token", f.tokenReadA}, {"notebook", f.notebookA},
			{"agent credential", f.agentA}, {"agent grant sign-in", f.grantA},
		}
	case callermatrix.HouseholdMember, callermatrix.LocationViewer:
		return []struct {
			name   string
			caller twoOwnerCaller
		}{
			{"token-page API token", f.memberTokenRead}, {"notebook", f.memberNotebook},
			{"agent credential", f.memberAgent}, {"agent grant sign-in", f.memberGrant},
		}
	case callermatrix.Friend:
		return []struct {
			name   string
			caller twoOwnerCaller
		}{
			{"token-page API token", f.friendTokenRead}, {"notebook", f.friendNotebook},
			{"agent credential", f.friendAgent}, {"agent grant sign-in", f.friendGrant},
		}
	case callermatrix.FormerGrantee:
		return []struct {
			name   string
			caller twoOwnerCaller
		}{
			{"token-page API token", f.formerToken}, {"notebook", f.formerNotebook},
			{"agent grant sign-in", f.formerGrant},
		}
	case callermatrix.FormerMember:
		return []struct {
			name   string
			caller twoOwnerCaller
		}{
			{"token-page API token", f.formerMemberToken}, {"notebook", f.formerMemberNotebook},
			{"agent grant sign-in", f.formerMemberGrant},
		}
	case callermatrix.Unrelated:
		return []struct {
			name   string
			caller twoOwnerCaller
		}{
			{"sign-in", f.ownerB},
		}
	}
	return nil
}

// TestTwoOwner_SharedCallerMatrix_CredentialReads runs every credential
// transport through the shared-content reads: API tokens, notebook and agent
// credentials, and the agent-grant sign-in, for each caller kind.
func TestTwoOwner_SharedCallerMatrix_CredentialReads(t *testing.T) {
	methods := []string{"ListBoards", "ListBoardsWithState", "GetBoardDetail", "ListSensors", "ListShares"}
	for _, name := range methods {
		t.Run(name, func(t *testing.T) {
			probe, ok := apiSharedMatrixProbes[name]
			require.Truef(t, ok, "no probe for %s", name)
			rule := apiAccessRules[name].Shared
			f := newTwoOwnerFixture(t)
			matrixSeedFixture(t, f)
			for _, kind := range callermatrix.Callers() {
				for _, tc := range matrixCredentialCallers(f, kind) {
					obs := probe.call(t, f, tc.caller, false)
					var shared matrixObservation
					if rule == apiSharedOptInRead {
						shared = probe.call(t, f, tc.caller, true)
					}
					matrixAssertCaller(t, name+"/"+tc.name, rule, kind, obs, shared)
				}
			}
		})
	}
}

// matrixSeedFixture adds one uniquely named sensor type/sensor on boardA and
// a readable board name, opens the friend share and seeds the ended share for
// the former grantee.
func matrixSeedFixture(t *testing.T, f *twoOwnerFixture) int64 {
	t.Helper()
	require.NoError(t, f.pool.QueryRow(f.ctx, `UPDATE board SET name = 'Matrix Owner A Board' WHERE board_id = $1 RETURNING board_id`, f.boardA).Scan(&f.boardA))
	typeID := seedSensorType(t, f.pool, "matrix-shared-type")
	seedSensor(t, f.pool, f.boardA, typeID, "matrix-shared-sensor")
	seedReading(t, f.pool, f.sensorA, time.Now(), true)
	shareID := twoOwnerOpenFriendShare(t, f, f.boardA)
	twoOwnerSeedFormerShare(t, f, f.boardA)
	return shareID
}

func matrixAssertCaller(t *testing.T, method string, rule apiSharedRule, kind callermatrix.CallerKind, obs, shared matrixObservation) {
	t.Helper()
	switch kind {
	case callermatrix.Owner:
		switch rule {
		case apiSharedOwnerOnly, apiSharedCallerOwn, apiSharedNamedRead:
			require.NoErrorf(t, obs.err, "owner %s failed", method)
			if rule == apiSharedNamedRead {
				matrixHasMarker(t, "owner", obs.text)
				assert.Contains(t, obs.text, "Two Owner A", "owner naming")
			}
		case apiSharedOptInRead:
			require.NoErrorf(t, obs.err, "owner %s failed", method)
			matrixHasMarker(t, "owner", obs.text)
		case apiSharedShares:
			require.NoError(t, obs.err)
			assert.Contains(t, obs.text, "Two Owner Friend", "owner sees its share recipient")
		case apiSharedMinimal:
			require.NoError(t, obs.err)
			assert.Contains(t, obs.text, "Matrix Owner A Board", "owner sees its board name")
		}
		return
	case callermatrix.Friend:
		switch rule {
		case apiSharedOwnerOnly:
			if obs.err == nil {
				matrixLeakCheck(t, "friend", obs.text)
				assert.NotContains(t, obs.text, "found=true", "a friend must not read owner config")
			} else {
				assert.Containsf(t, []codes.Code{codes.PermissionDenied, codes.NotFound, codes.FailedPrecondition},
					obs.code(), "friend refusal code: %v", obs.err)
			}
		case apiSharedCallerOwn:
			require.NoErrorf(t, obs.err, "friend %s failed", method)
			matrixLeakCheck(t, "friend", obs.text)
		case apiSharedOptInRead:
			require.NoErrorf(t, obs.err, "friend default %s failed", method)
			matrixLeakCheck(t, "friend default", obs.text)
			require.NoErrorf(t, shared.err, "friend include_shared %s failed", method)
			if method == "GetRegionTree" {
				// A friend holds no location share, so the region tree has nothing
				// shared to leave out or add.
				assert.NotContains(t, obs.text, `"shared_left_out":true`, "a friend has no shared locations")
				matrixLeakCheck(t, "friend include_shared", shared.text)
				return
			}
			assert.Contains(t, obs.text, `"shared_left_out":true`, "friend default announces shared content left out")
			matrixHasMarker(t, "friend include_shared", shared.text)
			assert.NotContains(t, shared.text, "two-owner-a-room", "a friend never sees the owner's location")
			if method != "ListSensorTypes" {
				assert.Contains(t, shared.text, "Two Owner A", "friend include_shared names the owner")
			}
		case apiSharedNamedRead:
			require.NoErrorf(t, obs.err, "friend named %s failed", method)
			matrixHasMarker(t, "friend named", obs.text)
			assert.Contains(t, obs.text, "Two Owner A", "friend named item names the owner")
			assert.NotContains(t, obs.text, "two-owner-a-room", "a friend never sees the owner's location")
		case apiSharedShares:
			require.NoError(t, obs.err)
			assert.Contains(t, obs.text, "Two Owner A", "friend sees the share owner")
		case apiSharedMinimal:
			require.NoError(t, obs.err)
			assert.NotContains(t, obs.text, "Matrix Owner A Board", "a friend is not the owner")
		}
		return
	case callermatrix.FormerGrantee, callermatrix.Unrelated:
		who := string(kind)
		switch rule {
		case apiSharedOwnerOnly:
			if obs.err == nil {
				matrixLeakCheck(t, who, obs.text)
				assert.NotContains(t, obs.text, "found=true", "%s must not read owner config", who)
			} else {
				assert.Containsf(t, []codes.Code{codes.PermissionDenied, codes.NotFound, codes.FailedPrecondition},
					obs.code(), "%s refusal code: %v", who, obs.err)
			}
		case apiSharedCallerOwn:
			require.NoErrorf(t, obs.err, "%s %s failed", who, method)
			matrixLeakCheck(t, who, obs.text)
		case apiSharedOptInRead:
			if obs.err == nil {
				matrixLeakCheck(t, who, obs.text)
				assert.NotContains(t, obs.text, `"shared_left_out":true`, "%s has no share to leave out", who)
			} else {
				assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied}, obs.code(),
					"%s refusal code: %v", who, obs.err)
			}
			if shared.err == nil {
				matrixLeakCheck(t, who+" include_shared", shared.text)
				assert.NotContains(t, shared.text, `"shared_left_out":true`, "%s has no share to leave out", who)
			} else {
				assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied}, shared.code(),
					"%s refusal code: %v", who, shared.err)
			}
		case apiSharedNamedRead:
			assert.Equalf(t, codes.NotFound, obs.code(), "%s named shared item is nonexistent", who)
			matrixLeakCheck(t, who, obs.text)
		case apiSharedShares:
			require.NoError(t, obs.err)
			matrixLeakCheck(t, who, obs.text)
			assert.NotContains(t, obs.text, "Two Owner Friend", "%s sees no share", who)
		case apiSharedMinimal:
			require.NoError(t, obs.err)
			assert.NotContains(t, obs.text, "Matrix Owner A Board", "%s is not the owner", who)
		}
	}
}

// matrixOtherMarkers identify ownerB's content; a support view of ownerA must
// never return any of them.
var matrixOtherMarkers = []string{"two-owner-b-board", "b-probe", "two-owner-b-room", "Two Owner B"}

// supportManagementMethods are the admin support-access RPCs themselves; an
// existing active support-access row legitimately changes their state, so the
// matrix checks they are never turned into support-view refusals.
var supportManagementMethods = map[string]bool{
	"StartSupportAccess":     true,
	"EndSupportAccess":       true,
	"GetActiveSupportAccess": true,
	"FindSupportUsers":       true,
	"ListSupportTrail":       true,
	"GetSupportNotice":       true,
	"MarkSupportTrailOpened": true,
}

// supportVolatileMethods are the probes whose success answer carries a value
// or state change that differs between two equivalent calls.
var supportVolatileMethods = map[string]bool{
	"CreateEnrolmentCode":     true,
	"ReassignBoardOwner":      true,
	"ClearBoardOwner":         true,
	"EndBoardShare":           true,
	"ShareWithHousehold":      true,
	"EndHouseholdShare":       true,
	"WithdrawFirmwareRelease": true,
	"ImportFirmwareRelease":   true,
	"CreateHousehold":         true,
}

// supportAdminGlobalMethods are admin-only lists whose own answers cover every
// user's boards or every user, not just the target's content.
var supportAdminGlobalMethods = map[string]bool{
	"ListOwnedBoards": true,
	"ListUsers":       true,
}

var supportTimestampRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z`)

func supportMatrixNormalize(s string) string {
	return supportTimestampRE.ReplaceAllString(s, "<ts>")
}

func supportMatrixNoThirdParty(t *testing.T, method, who, text string) {
	t.Helper()
	if supportAdminGlobalMethods[method] {
		return
	}
	for _, marker := range matrixOtherMarkers {
		assert.NotContainsf(t, text, marker, "%s leaks third-party content", who)
	}
}

// supportMatrixAssertSame checks that two answers are access-wise identical:
// the same code and error message, the same presence of ownerA content, and
// the same body apart from timestamps (and generated values on write probes).
func supportMatrixAssertSame(t *testing.T, who string, want, got matrixObservation, ignoreText bool) {
	t.Helper()
	require.Equalf(t, want.code(), got.code(), "%s: status differs: want %v, got %v", who, want.err, got.err)
	if want.err != nil {
		require.Equalf(t, status.Convert(want.err).Message(), status.Convert(got.err).Message(), "%s: error message differs", who)
		return
	}
	require.Equalf(t, matrixContainsMarker(want.text), matrixContainsMarker(got.text), "%s: owner content presence differs", who)
	if !ignoreText {
		require.Equalf(t, supportMatrixNormalize(want.text), supportMatrixNormalize(got.text), "%s: answer differs", who)
	}
}

func supportMatrixFixture(t *testing.T, probe apiMatrixProbe) *twoOwnerFixture {
	t.Helper()
	f := newTwoOwnerFixture(t)
	matrixSeedFixture(t, f)
	twoOwnerSupportAccessWebEnv(t)
	if probe.setup != nil {
		probe.setup(t, f)
	}
	return f
}

type supportMatrixAccesses struct {
	activeID int64
	endedID  int64
	otherID  int64
}

func supportMatrixSeedAccesses(t *testing.T, f *twoOwnerFixture) supportMatrixAccesses {
	t.Helper()
	active, err := f.repo.Create(f.ctx, f.adminID, f.ownerAID, "support matrix active")
	require.NoError(t, err)
	ended, err := f.repo.Create(f.ctx, f.adminID, f.ownerAID, "support matrix ended")
	require.NoError(t, err)
	require.NoError(t, f.repo.End(f.ctx, ended.SupportAccessID, f.adminID))
	// A support access for a different user/admin: its id must not widen this admin.
	other, err := f.repo.Create(f.ctx, f.friendID, f.ownerAID, "support matrix other user")
	require.NoError(t, err)
	return supportMatrixAccesses{activeID: active.SupportAccessID, endedID: ended.SupportAccessID, otherID: other.SupportAccessID}
}

func supportMatrixCaller(base twoOwnerCaller, accessID int64) twoOwnerCaller {
	base.supportAccessID = accessID
	return base
}

// TestTwoOwner_SupportAccessMatrix checks every API method as a signed-in web
// admin with an active support access, an ended one, one for a different user,
// and none, against the method's declared support-access rule.
func TestTwoOwner_SupportAccessMatrix(t *testing.T) {
	names := make([]string, 0, len(apiAccessRules))
	for name := range apiAccessRules {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		probe, ok := apiSharedMatrixProbes[name]
		if !ok {
			t.Errorf("API method %s has no support-access caller-matrix probe", name)
			continue
		}
		rule := apiAccessRules[name].Support
		if rule == "" {
			t.Errorf("API method %s has no declared support-access rule", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			if supportManagementMethods[name] {
				testSupportManagementMethod(t, name, probe)
				return
			}
			ignoreText := supportVolatileMethods[name]
			if ignoreText {
				testSupportMatrixVolatile(t, name, probe, rule)
				return
			}

			// Baseline: the same admin with no support access and no metadata.
			fNone := supportMatrixFixture(t, probe)
			obsNone := probe.call(t, fNone, fNone.admin, false)
			supportMatrixNoThirdParty(t, name, name+"/none", obsNone.text)

			// Active support access present: ordinary requests answer as if none existed.
			fActive := supportMatrixFixture(t, probe)
			accesses := supportMatrixSeedAccesses(t, fActive)
			obsOrdinary := probe.call(t, fActive, fActive.admin, false)
			supportMatrixAssertSame(t, name+"/active-ordinary", obsNone, obsOrdinary, ignoreText)

			// Ended access metadata is ignored and answers as ordinary.
			obsEnded := probe.call(t, fActive, supportMatrixCaller(fActive.admin, accesses.endedID), false)
			supportMatrixAssertSame(t, name+"/ended", obsOrdinary, obsEnded, ignoreText)

			// Another user's active access metadata is ignored and answers as ordinary.
			obsOther := probe.call(t, fActive, supportMatrixCaller(fActive.admin, accesses.otherID), false)
			supportMatrixAssertSame(t, name+"/other-user", obsOrdinary, obsOther, ignoreText)

			// The support-view request follows the declared rule.
			before := credentialScopeSnapshot(t, fActive.pool)
			obsSupport := probe.call(t, fActive, supportMatrixCaller(fActive.admin, accesses.activeID), false)
			switch rule {
			case apiSupportServed:
				require.Equalf(t, codes.OK, obsSupport.code(), "active support view %s: %v", name, obsSupport.err)
				supportMatrixNoThirdParty(t, name, name+"/support", obsSupport.text)
			case apiSupportRefused:
				require.Equalf(t, codes.PermissionDenied, obsSupport.code(), "refused support call %s: %v", name, obsSupport.err)
				matrixLeakCheck(t, "support refused "+name, obsSupport.text)
				after := credentialScopeSnapshot(t, fActive.pool)
				require.Equal(t, before, after, "refused support call %s changed the database", name)
			case apiSupportUnaffected:
				supportMatrixAssertSame(t, name+"/support-unaffected", obsOrdinary, obsSupport, ignoreText)
			default:
				t.Fatalf("method %s has unknown support rule %q", name, rule)
			}

			// Token, notebook, agent and grant callers ignore the metadata even when they send it.
			testSupportMatrixCredentials(t, name, probe, fActive, accesses)
		})
	}
}

func supportMatrixScenario(t *testing.T, probe apiMatrixProbe, state string) (matrixObservation, *twoOwnerFixture) {
	t.Helper()
	f := supportMatrixFixture(t, probe)
	c := f.admin
	if state != "none" {
		accesses := supportMatrixSeedAccesses(t, f)
		switch state {
		case "ended":
			c.supportAccessID = accesses.endedID
		case "other":
			c.supportAccessID = accesses.otherID
		case "support":
			c.supportAccessID = accesses.activeID
		}
	}
	return probe.call(t, f, c, false), f
}

// testSupportMatrixVolatile covers methods whose own admin call changes state
// or returns a generated value, so each state runs on its own fresh fixture.
func testSupportMatrixVolatile(t *testing.T, name string, probe apiMatrixProbe, rule string) {
	t.Helper()
	obsNone, _ := supportMatrixScenario(t, probe, "none")
	supportMatrixNoThirdParty(t, name, name+"/none", obsNone.text)
	obsOrdinary, _ := supportMatrixScenario(t, probe, "ordinary")
	supportMatrixAssertSame(t, name+"/active-ordinary", obsNone, obsOrdinary, true)
	obsEnded, _ := supportMatrixScenario(t, probe, "ended")
	supportMatrixAssertSame(t, name+"/ended", obsOrdinary, obsEnded, true)
	obsOther, _ := supportMatrixScenario(t, probe, "other-user")
	supportMatrixAssertSame(t, name+"/other-user", obsOrdinary, obsOther, true)

	fCred := supportMatrixFixture(t, probe)
	accesses := supportMatrixSeedAccesses(t, fCred)
	before := credentialScopeSnapshot(t, fCred.pool)
	obsSupport := probe.call(t, fCred, supportMatrixCaller(fCred.admin, accesses.activeID), false)
	switch rule {
	case apiSupportServed:
		require.Equalf(t, codes.OK, obsSupport.code(), "active support view %s: %v", name, obsSupport.err)
	case apiSupportRefused:
		require.Equalf(t, codes.PermissionDenied, obsSupport.code(), "refused support call %s: %v", name, obsSupport.err)
		matrixLeakCheck(t, "support refused "+name, obsSupport.text)
		after := credentialScopeSnapshot(t, fCred.pool)
		require.Equal(t, before, after, "refused support call %s changed the database", name)
	case apiSupportUnaffected:
		supportMatrixAssertSame(t, name+"/support-unaffected", obsNone, obsSupport, true)
	default:
		t.Fatalf("method %s has unknown support rule %q", name, rule)
	}
	testSupportMatrixCredentials(t, name, probe, fCred, accesses)
}

func testSupportManagementMethod(t *testing.T, name string, probe apiMatrixProbe) {
	t.Helper()
	if apiAccessRules[name].Support != apiSupportUnaffected {
		t.Fatalf("support-management method %s must declare its support rule unaffected", name)
	}
	f := supportMatrixFixture(t, probe)
	accesses := supportMatrixSeedAccesses(t, f)
	for _, state := range []struct {
		name     string
		accessID int64
	}{
		{"none", 0},
		{"ended", accesses.endedID},
		{"other-user", accesses.otherID},
		{"active", accesses.activeID},
	} {
		obs := probe.call(t, f, supportMatrixCaller(f.admin, state.accessID), false)
		assert.NotEqualf(t, codes.PermissionDenied, obs.code(),
			"%s under %s support state must be unaffected, not a view-only refusal: %v", name, state.name, obs.err)
	}
}

func testSupportMatrixCredentials(t *testing.T, name string, probe apiMatrixProbe, f *twoOwnerFixture, accesses supportMatrixAccesses) {
	t.Helper()
	rawToken, _, err := f.tokens.MintTokensPage(f.ctx, f.admin.sub, "support-admin-token", true)
	require.NoError(t, err)
	rawNotebook, _, err := f.tokens.MintNamed(f.ctx, f.admin.sub, "support-admin-notebook")
	require.NoError(t, err)
	rawAgent, _, err := f.tokens.Mint(f.ctx, f.admin.sub)
	require.NoError(t, err)
	transports := []struct {
		name   string
		caller twoOwnerCaller
	}{
		{"token", twoOwnerCaller{bearer: rawToken}},
		{"notebook", twoOwnerCaller{bearer: rawNotebook}},
		{"agent", twoOwnerCaller{bearer: rawAgent}},
		{"grant", twoOwnerCaller{sub: f.admin.sub, azp: twoOwnerGrantClient}},
	}
	fCred := f
	credAccesses := accesses
	if supportManagementMethods[name] {
		fCred = supportMatrixFixture(t, probe)
		credAccesses = supportMatrixSeedAccesses(t, fCred)
	}
	ignoreText := supportVolatileMethods[name]
	for _, tc := range transports {
		plain := probe.call(t, fCred, tc.caller, false)
		withMD := probe.call(t, fCred, supportMatrixCaller(tc.caller, credAccesses.activeID), false)
		supportMatrixAssertSame(t, name+"/"+tc.name+"-metadata", plain, withMD, ignoreText)
		supportMatrixNoThirdParty(t, name, name+"/"+tc.name, withMD.text)
	}
}
