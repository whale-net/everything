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
	case callermatrix.Friend:
		return f.friend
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
	"ListSensors": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListSensors(f.as(c), &pb.ListSensorsRequest{IncludeShared: shared})
		return matrixUnary(m, err)
	}},
	"ListSensorTypes": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.ListSensorTypes(f.as(c), &pb.ListSensorTypesRequest{IncludeShared: shared})
		return matrixUnary(m, err)
	}},
	"GetRegionTree": {call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
		m, err := f.client.GetRegionTree(f.as(c), &pb.GetRegionTreeRequest{})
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
			for _, kind := range []callermatrix.CallerKind{
				callermatrix.Friend, callermatrix.FormerGrantee, callermatrix.Unrelated, callermatrix.Owner,
			} {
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
				for _, kind := range callermatrix.Callers() {
					assert.Equalf(t, want, results[kind].key(), "%s: every caller sees the same public shared catalog", kind)
				}
			case apiSharedRoleOnly:
				want := results[callermatrix.Owner].code()
				for _, kind := range callermatrix.Callers() {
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
			assert.Contains(t, obs.text, `"shared_left_out":true`, "friend default announces shared content left out")
			require.NoErrorf(t, shared.err, "friend include_shared %s failed", method)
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
