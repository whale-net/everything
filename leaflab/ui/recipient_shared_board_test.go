package main

// Recipient views of a board shared view-only (M15-07): a friend sees the
// latest values, figures, history, dashboards, timeline and live stream
// marked with the owner's name, never owner-only controls or location,
// wiring, firmware or the owner's email. Once the share ends every board
// page answers not-found and an open stream closes without sending more.

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/htmxsse"
	"github.com/whale-net/everything/libs/go/rmq"
)

const (
	recipientSharedBoardID          = int64(7)
	recipientSharedSensorID         = int64(10)
	recipientSharedInactiveSensorID = int64(11)
	recipientSharedSilentSensorID   = int64(12)
	recipientSharedPeerSensorID     = int64(13)
	recipientSharedOwnBoardID       = int64(21)
	recipientSharedOwnRegionID      = int64(42)
	recipientSharedSecretRegionID   = int64(99)

	recipientSharedDeviceID      = "leaflab-recipient0007"
	recipientSharedBoardName     = "Alice Greenhouse"
	recipientSharedOwnerName     = "Alice Owner"
	recipientSharedOwnerEmail    = "alice.owner@private.test"
	recipientSharedSecretRegion  = "Alice Secret Greenhouse"
	recipientSharedOwnBoardName  = "My Porch"
	recipientSharedOwnRegionName = "My Garden"

	// recipientSharedWriteRefusal is the API's refusal message for a friend's
	// direct write.
	recipientSharedWriteRefusal = "only the board's owner can change it"
	recipientSharedNotOwnerMsg  = "You do not own this board."
)

func recipientSharedTime() time.Time {
	return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
}

// recipientSharedBoardFake answers as leaflab-api does for one board shared
// view-only with the caller: limited disclosure while shared is true, and
// NotFound for the board and its sensors once the share ends. Writes are
// refused with PermissionDenied and change nothing.
type recipientSharedBoardFake struct {
	leaflabapipb.LeafLabAPIClient

	shared           atomic.Bool
	leakOwnerContact atomic.Bool

	mu                  sync.Mutex
	listBoardsReqs      []*leaflabapipb.ListBoardsWithStateRequest
	listSensorsReqs     []*leaflabapipb.ListSensorsRequest
	listSensorTypesReqs []*leaflabapipb.ListSensorTypesRequest
	queryReqs           []*leaflabapipb.QueryReadingsRequest
	writes              []string
	boardName           string
	released            bool
	sharedWith          []string
}

func newRecipientSharedBoardFake(shared bool) *recipientSharedBoardFake {
	f := &recipientSharedBoardFake{boardName: recipientSharedBoardName}
	f.shared.Store(shared)
	return f
}

func recipientSharedApp(fake *recipientSharedBoardFake) *App {
	return &App{api: &LeafLabClient{api: fake}}
}

func (f *recipientSharedBoardFake) boardVisible() bool { return f.shared.Load() }

func (f *recipientSharedBoardFake) recordWrite(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, name)
}

func (f *recipientSharedBoardFake) writeAttempts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.writes))
	copy(out, f.writes)
	return out
}

func (f *recipientSharedBoardFake) boardState() (name string, released bool, sharedWith []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.boardName, f.released, append([]string(nil), f.sharedWith...)
}

func (f *recipientSharedBoardFake) queries() []*leaflabapipb.QueryReadingsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*leaflabapipb.QueryReadingsRequest, len(f.queryReqs))
	copy(out, f.queryReqs)
	return out
}

func (f *recipientSharedBoardFake) listBoardsRequests() []*leaflabapipb.ListBoardsWithStateRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*leaflabapipb.ListBoardsWithStateRequest, len(f.listBoardsReqs))
	copy(out, f.listBoardsReqs)
	return out
}

func (f *recipientSharedBoardFake) listSensorsRequests() []*leaflabapipb.ListSensorsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*leaflabapipb.ListSensorsRequest, len(f.listSensorsReqs))
	copy(out, f.listSensorsReqs)
	return out
}

func (f *recipientSharedBoardFake) listSensorTypesRequests() []*leaflabapipb.ListSensorTypesRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*leaflabapipb.ListSensorTypesRequest, len(f.listSensorTypesReqs))
	copy(out, f.listSensorTypesReqs)
	return out
}

func (f *recipientSharedBoardFake) sharedSeries(sensorID int64, sensorName string, boardID int64, boardName, sensorType, unit string) *leaflabapipb.ReadingSeries {
	t0 := recipientSharedTime()
	return &leaflabapipb.ReadingSeries{
		SensorId:         sensorID,
		Label:            sensorName,
		SensorName:       sensorName,
		BoardId:          boardID,
		BoardName:        boardName,
		SensorType:       sensorType,
		Unit:             unit,
		AccessLevel:      "view",
		OwnerDisplayName: recipientSharedOwnerName,
		Points: []*leaflabapipb.SeriesPoint{{
			Time:    timestamppb.New(t0),
			Average: 21.5, Min: 20.2, Max: 22.8, Count: 1,
			MinTime: timestamppb.New(t0), MaxTime: timestamppb.New(t0),
		}},
	}
}

func (f *recipientSharedBoardFake) GetBoardDetail(_ context.Context, in *leaflabapipb.GetBoardDetailRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	if in.GetBoardId() != recipientSharedBoardID || !f.boardVisible() {
		return nil, status.Error(codes.NotFound, "board not found")
	}
	t0 := recipientSharedTime()
	address := uint32(0x44)
	regionID := recipientSharedSecretRegionID
	resp := &leaflabapipb.GetBoardDetailResponse{
		BoardId:          recipientSharedBoardID,
		DeviceId:         recipientSharedDeviceID,
		BoardName:        recipientSharedBoardName,
		OwnedByCaller:    false,
		AccessLevel:      "view",
		OwnerDisplayName: recipientSharedOwnerName,
		Online:           true,
		// Location and wiring are never disclosed to a friend; set here so a
		// regression that renders them fails.
		RecordedRegionId:   &regionID,
		RecordedRegionName: recipientSharedSecretRegion,
		Sensors: []*leaflabapipb.SensorDetail{{
			SensorId:       recipientSharedSensorID,
			SensorName:     "canopy-temp",
			SensorTypeName: "Temperature",
			Unit:           "°C",
			ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_STALE,
			State:          leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
			LatestReading: &leaflabapipb.LatestReading{
				Value:      21.5,
				Valid:      true,
				RecordedAt: timestamppb.New(t0),
			},
			RegionId:   &regionID,
			RegionName: recipientSharedSecretRegion,
			I2CAddress: &address,
			MuxPath:    []*configpb.MuxHop{{MuxAddress: 0x70, MuxChannel: 3}},
		}},
	}
	if f.leakOwnerContact.Load() {
		resp.Owner = &leaflabapipb.LeafLabUser{
			DisplayName:       recipientSharedOwnerName,
			PreferredUsername: "alice",
			Email:             recipientSharedOwnerEmail,
		}
	}
	return resp, nil
}

func (f *recipientSharedBoardFake) ListBoardsWithState(_ context.Context, in *leaflabapipb.ListBoardsWithStateRequest, _ ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	f.mu.Lock()
	f.listBoardsReqs = append(f.listBoardsReqs, in)
	f.mu.Unlock()

	boards := []*leaflabapipb.BoardWithState{{
		BoardId:        recipientSharedOwnBoardID,
		DeviceId:       "leaflab-recipient0021",
		BoardName:      recipientSharedOwnBoardName,
		OwnedByCaller:  true,
		ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING,
	}}
	if !in.GetIncludeShared() {
		return &leaflabapipb.ListBoardsWithStateResponse{
			Boards:        boards,
			SharedLeftOut: f.boardVisible(),
		}, nil
	}
	if f.boardVisible() {
		t0 := recipientSharedTime()
		owner := (*leaflabapipb.LeafLabUser)(nil)
		if f.leakOwnerContact.Load() {
			owner = &leaflabapipb.LeafLabUser{DisplayName: recipientSharedOwnerName, Email: recipientSharedOwnerEmail}
		}
		boards = append(boards, &leaflabapipb.BoardWithState{
			BoardId:          recipientSharedBoardID,
			DeviceId:         recipientSharedDeviceID,
			BoardName:        recipientSharedBoardName,
			OwnedByCaller:    false,
			Owner:            owner,
			OwnerDisplayName: recipientSharedOwnerName,
			AccessLevel:      "view",
			ReportingState:   leaflabapipb.ReportingState_REPORTING_STATE_STALE,
			LastReadingAt:    timestamppb.New(t0),
		})
	}
	return &leaflabapipb.ListBoardsWithStateResponse{Boards: boards}, nil
}

func (f *recipientSharedBoardFake) QueryReadings(_ context.Context, in *leaflabapipb.QueryReadingsRequest, _ ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	f.mu.Lock()
	f.queryReqs = append(f.queryReqs, in)
	f.mu.Unlock()

	filter := in.GetFilter()
	t0 := recipientSharedTime()
	shared := f.boardVisible()

	switch {
	case len(filter.GetBoardIds()) > 0:
		if !shared {
			return nil, status.Error(codes.NotFound, "board 7 not found")
		}
		return &leaflabapipb.QueryReadingsResponse{
			From:     timestamppb.New(t0.Add(-7 * 24 * time.Hour)),
			To:       timestamppb.New(t0),
			TimeZone: "America/New_York",
			Series: []*leaflabapipb.ReadingSeries{
				f.sharedSeries(recipientSharedSensorID, "canopy-temp", recipientSharedBoardID, recipientSharedBoardName, "temperature", "°C"),
				f.sharedSeries(recipientSharedInactiveSensorID, "soil-temp", recipientSharedBoardID, recipientSharedBoardName, "temperature", "°C"),
			},
		}, nil
	case len(filter.GetSensorIds()) > 0:
		if !shared {
			return nil, status.Error(codes.NotFound, "sensor 10 not found")
		}
		var series []*leaflabapipb.ReadingSeries
		for _, id := range filter.GetSensorIds() {
			if id == recipientSharedSensorID {
				series = append(series, f.sharedSeries(id, "canopy-temp", recipientSharedBoardID, recipientSharedBoardName, "temperature", "°C"))
			}
		}
		return &leaflabapipb.QueryReadingsResponse{
			From:     timestamppb.New(t0.Add(-24 * time.Hour)),
			To:       timestamppb.New(t0),
			TimeZone: "America/New_York",
			Series:   series,
		}, nil
	case len(filter.GetRegionIds()) > 0:
		if !shared {
			return &leaflabapipb.QueryReadingsResponse{TimeZone: "America/New_York"}, nil
		}
		if in.GetGrouping() == leaflabapipb.Grouping_GROUPING_AVERAGE {
			return &leaflabapipb.QueryReadingsResponse{
				TimeZone: "America/New_York",
				Series: []*leaflabapipb.ReadingSeries{{
					Label:      "temperature average",
					SensorType: "temperature",
					Unit:       "°C",
					Points: []*leaflabapipb.SeriesPoint{{
						Time: timestamppb.New(t0), Average: 21.5, Min: 20.2, Max: 22.8, Count: 2,
					}},
				}},
			}, nil
		}
		return &leaflabapipb.QueryReadingsResponse{
			TimeZone: "America/New_York",
			Series:   []*leaflabapipb.ReadingSeries{f.sharedSeries(recipientSharedSensorID, "canopy-temp", recipientSharedBoardID, recipientSharedBoardName, "temperature", "°C")},
		}, nil
	case len(filter.GetSensorTypes()) > 0:
		if !shared {
			// A friend with no own sensors of this type sees nothing shared.
			return &leaflabapipb.QueryReadingsResponse{}, nil
		}
		if in.GetWholePeriod() {
			// The sensor-history picker lists peers of the same type,
			// including another shared sensor.
			return &leaflabapipb.QueryReadingsResponse{
				Series: []*leaflabapipb.ReadingSeries{
					f.sharedSeries(recipientSharedPeerSensorID, "soil-temp", recipientSharedBoardID, recipientSharedBoardName, "temperature", "°C"),
				},
			}, nil
		}
		return &leaflabapipb.QueryReadingsResponse{
			From:     timestamppb.New(t0.Add(-7 * 24 * time.Hour)),
			To:       timestamppb.New(t0),
			TimeZone: "America/New_York",
			Series:   []*leaflabapipb.ReadingSeries{f.sharedSeries(recipientSharedSensorID, "canopy-temp", recipientSharedBoardID, recipientSharedBoardName, "temperature", "°C")},
		}, nil
	default:
		return &leaflabapipb.QueryReadingsResponse{}, nil
	}
}

func (f *recipientSharedBoardFake) ListSensors(_ context.Context, in *leaflabapipb.ListSensorsRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error) {
	f.mu.Lock()
	f.listSensorsReqs = append(f.listSensorsReqs, in)
	f.mu.Unlock()

	if !f.boardVisible() {
		return &leaflabapipb.ListSensorsResponse{}, nil
	}
	shared := func(s *leaflabapipb.SensorSummary) *leaflabapipb.SensorSummary {
		s.AccessLevel = "view"
		s.OwnerDisplayName = recipientSharedOwnerName
		if s.RegionId == nil {
			regionID := recipientSharedSecretRegionID
			s.RegionId = &regionID
		}
		// The API never discloses location to a friend; set here so a
		// regression that renders it fails.
		s.CurrentLocationPath = recipientSharedSecretRegion
		return s
	}
	switch {
	case in.RegionId != nil:
		if in.GetRegionId() != recipientSharedOwnRegionID {
			return nil, status.Error(codes.NotFound, "region not found")
		}
		return &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				shared(&leaflabapipb.SensorSummary{
					SensorId: recipientSharedSensorID, SensorName: "canopy-temp",
					BoardId: recipientSharedBoardID, BoardName: recipientSharedBoardName,
					SensorType: "temperature", Unit: "°C",
					State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
				}),
				shared(&leaflabapipb.SensorSummary{
					SensorId: recipientSharedSilentSensorID, SensorName: "canopy-humidity",
					BoardId: recipientSharedBoardID, BoardName: recipientSharedBoardName,
					SensorType: "temperature", Unit: "°C",
					State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
				}),
			},
		}, nil
	case in.BoardId != nil:
		if in.GetBoardId() != recipientSharedBoardID {
			return &leaflabapipb.ListSensorsResponse{}, nil
		}
		return &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				shared(&leaflabapipb.SensorSummary{
					SensorId: recipientSharedSensorID, SensorName: "canopy-temp",
					BoardId: recipientSharedBoardID, BoardName: recipientSharedBoardName,
					SensorType: "temperature", Unit: "°C",
					State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
				}),
				shared(&leaflabapipb.SensorSummary{
					SensorId: recipientSharedInactiveSensorID, SensorName: "soil-temp",
					BoardId: recipientSharedBoardID, BoardName: recipientSharedBoardName,
					SensorType: "temperature", Unit: "°C",
					State: leaflabapipb.SensorState_SENSOR_STATE_INACTIVE,
				}),
			},
		}, nil
	case in.SensorType != nil:
		if in.GetSensorType() != "temperature" {
			return &leaflabapipb.ListSensorsResponse{}, nil
		}
		return &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				shared(&leaflabapipb.SensorSummary{
					SensorId: recipientSharedSensorID, SensorName: "canopy-temp",
					BoardId: recipientSharedBoardID, BoardName: recipientSharedBoardName,
					SensorType: "temperature", Unit: "°C",
					State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
				}),
				shared(&leaflabapipb.SensorSummary{
					SensorId: recipientSharedSilentSensorID, SensorName: "canopy-humidity",
					BoardId: recipientSharedBoardID, BoardName: recipientSharedBoardName,
					SensorType: "temperature", Unit: "°C",
					State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
				}),
			},
		}, nil
	default:
		return &leaflabapipb.ListSensorsResponse{}, nil
	}
}

func (f *recipientSharedBoardFake) ListSensorTypes(_ context.Context, in *leaflabapipb.ListSensorTypesRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSensorTypesResponse, error) {
	f.mu.Lock()
	f.listSensorTypesReqs = append(f.listSensorTypesReqs, in)
	f.mu.Unlock()

	if !in.GetIncludeShared() {
		return &leaflabapipb.ListSensorTypesResponse{SharedLeftOut: f.boardVisible()}, nil
	}
	if !f.boardVisible() {
		return &leaflabapipb.ListSensorTypesResponse{}, nil
	}
	return &leaflabapipb.ListSensorTypesResponse{SensorTypes: []string{"temperature"}}, nil
}

func (f *recipientSharedBoardFake) GetBoardSensorTimeline(_ context.Context, in *leaflabapipb.GetBoardSensorTimelineRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardSensorTimelineResponse, error) {
	if in.GetBoardId() != recipientSharedBoardID || !f.boardVisible() {
		return nil, status.Error(codes.NotFound, "board not found")
	}
	t0 := recipientSharedTime()
	address := uint32(0x44)
	return &leaflabapipb.GetBoardSensorTimelineResponse{
		DeviceId:         recipientSharedDeviceID,
		BoardName:        recipientSharedBoardName,
		OwnerDisplayName: recipientSharedOwnerName,
		AccessLevel:      "view",
		Sensors: []*leaflabapipb.SensorTimelineRow{{
			SensorId:       recipientSharedSensorID,
			SensorName:     "canopy-temp",
			SensorTypeName: "Temperature",
			Unit:           "°C",
			// Location and wiring are never disclosed to a friend; set here
			// so a regression that renders them fails.
			RegionName: recipientSharedSecretRegion,
			State:      leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
			LastHeard:  timestamppb.New(t0),
			Periods: []*leaflabapipb.SensorTimelinePeriod{{
				SensorName: "canopy-temp",
				RegionName: recipientSharedSecretRegion,
				I2CAddress: &address,
				MuxPath:    []*configpb.MuxHop{{MuxAddress: 0x70, MuxChannel: 3}},
				Start:      timestamppb.New(t0.Add(-2 * time.Hour)),
				End:        timestamppb.New(t0.Add(-time.Hour)),
			}, {
				SensorName: "canopy-temp",
				Start:      timestamppb.New(t0.Add(-time.Hour)),
			}},
		}},
	}, nil
}

func (f *recipientSharedBoardFake) GetUserSettings(_ context.Context, _ *leaflabapipb.GetUserSettingsRequest, _ ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error) {
	return &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"}, nil
}

func (f *recipientSharedBoardFake) GetRegionTree(_ context.Context, _ *leaflabapipb.GetRegionTreeRequest, _ ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	return &leaflabapipb.GetRegionTreeResponse{
		Regions: []*leaflabapipb.RegionTreeNode{{
			RegionId: recipientSharedOwnRegionID,
			Name:     recipientSharedOwnRegionName,
		}},
	}, nil
}

func (f *recipientSharedBoardFake) ListSensorChanges(context.Context, *leaflabapipb.ListSensorChangesRequest, ...grpc.CallOption) (*leaflabapipb.ListSensorChangesResponse, error) {
	return &leaflabapipb.ListSensorChangesResponse{}, nil
}

func (f *recipientSharedBoardFake) ListChipTypes(context.Context, *leaflabapipb.ListChipTypesRequest, ...grpc.CallOption) (*leaflabapipb.ListChipTypesResponse, error) {
	return &leaflabapipb.ListChipTypesResponse{}, nil
}

// refuseWrite records one attempt and answers PermissionDenied for a shared
// board, NotFound once the share has ended.
func (f *recipientSharedBoardFake) refuseWrite(name string) error {
	f.recordWrite(name)
	if !f.boardVisible() {
		return status.Error(codes.NotFound, "board not found")
	}
	return status.Error(codes.PermissionDenied, recipientSharedWriteRefusal)
}

func (f *recipientSharedBoardFake) RenameBoard(context.Context, *leaflabapipb.RenameBoardRequest, ...grpc.CallOption) (*leaflabapipb.RenameBoardResponse, error) {
	return nil, f.refuseWrite("RenameBoard")
}

func (f *recipientSharedBoardFake) ReleaseBoard(context.Context, *leaflabapipb.ReleaseBoardRequest, ...grpc.CallOption) (*leaflabapipb.ReleaseBoardResponse, error) {
	return nil, f.refuseWrite("ReleaseBoard")
}

func (f *recipientSharedBoardFake) PlaceSensor(context.Context, *leaflabapipb.PlaceSensorRequest, ...grpc.CallOption) (*leaflabapipb.PlaceSensorResponse, error) {
	return nil, f.refuseWrite("PlaceSensor")
}

func (f *recipientSharedBoardFake) SetBoardRegion(context.Context, *leaflabapipb.SetBoardRegionRequest, ...grpc.CallOption) (*leaflabapipb.SetBoardRegionResponse, error) {
	return nil, f.refuseWrite("SetBoardRegion")
}

func (f *recipientSharedBoardFake) ApproveRelease(context.Context, *leaflabapipb.ApproveReleaseRequest, ...grpc.CallOption) (*leaflabapipb.ApproveReleaseResponse, error) {
	return nil, f.refuseWrite("ApproveRelease")
}

func (f *recipientSharedBoardFake) RetireSensor(context.Context, *leaflabapipb.RetireSensorRequest, ...grpc.CallOption) (*leaflabapipb.RetireSensorResponse, error) {
	return nil, f.refuseWrite("RetireSensor")
}

func (f *recipientSharedBoardFake) AddSensorChip(context.Context, *leaflabapipb.AddSensorChipRequest, ...grpc.CallOption) (*leaflabapipb.AddSensorChipResponse, error) {
	return nil, f.refuseWrite("AddSensorChip")
}

func (f *recipientSharedBoardFake) ShareBoard(context.Context, *leaflabapipb.ShareBoardRequest, ...grpc.CallOption) (*leaflabapipb.ShareBoardResponse, error) {
	return nil, f.refuseWrite("ShareBoard")
}

// --- assertion helpers --------------------------------------------------------

func assertRecipientSharedOwnerSecretsAbsent(t *testing.T, body string) {
	t.Helper()
	assert.NotContains(t, body, recipientSharedOwnerEmail, "owner email must never be rendered")
	assert.NotContains(t, body, recipientSharedSecretRegion, "location must never be rendered")
	assert.NotContains(t, body, "0x44", "wiring address must never be rendered")
	assert.NotContains(t, body, "0x70", "wiring mux must never be rendered")
}

func assertNoRecipientSharedOwnerControls(t *testing.T, body string) {
	t.Helper()
	for _, marker := range []string{
		"<form", "<input", "<select", "<textarea",
		`/boards/7/rename`, `/boards/7/release`, `/boards/7/share`, `/boards/7/region`,
		`/boards/7/chips`, `/boards/7/firmware`, `/sensors/10/place`, `/sensors/10/retire`,
		`/sensors/10/rename`, `id="add-chip"`, `rewire-chip-`, `id="board-share-panel"`,
		`tab=edit`, `tab=history`, `tab=sensor-history`, `tab=share`,
		"Wiring history", "Share this board", "Build history", "Sensor changes",
	} {
		assert.NotContains(t, body, marker, "owner-only control or section leaked to a friend")
	}
}

func assertAllQueriesIncludeShared(t *testing.T, reqs []*leaflabapipb.QueryReadingsRequest) {
	t.Helper()
	require.NotEmpty(t, reqs)
	for _, r := range reqs {
		assert.True(t, r.GetIncludeShared(), "QueryReadings must set include_shared")
	}
}

func assertAllListSensorsIncludeShared(t *testing.T, reqs []*leaflabapipb.ListSensorsRequest) {
	t.Helper()
	require.NotEmpty(t, reqs)
	for _, r := range reqs {
		assert.True(t, r.GetIncludeShared(), "ListSensors must set include_shared")
	}
}

func recipientSharedGet(t *testing.T, app *App, handler func(http.ResponseWriter, *http.Request), req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

// --- friend views -------------------------------------------------------------

func TestRecipientSharedBoard_FriendBoardDetailOverview(t *testing.T) {
	fake := newRecipientSharedBoardFake(true)
	app := recipientSharedApp(fake)

	rec := recipientSharedGet(t, app, app.handleBoardDetail, newBoardDetailRequest("7"))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	// Latest value, its reading time, the stale marker and the 7-day figures.
	for _, want := range []string{
		"canopy-temp", "Temperature", "21.5 °C", "Last reading 2026-12-20 07:00", "Stale",
		"Average", "20.2 °C", "22.8 °C",
		"Alice Greenhouse", "shared by " + recipientSharedOwnerName,
		`href="/boards/7/dashboard"`, `href="/boards/7/timeline"`,
		`/sensors/10/history?`,
	} {
		assert.Contains(t, body, want)
	}
	assertNoRecipientSharedOwnerControls(t, body)
	assertRecipientSharedOwnerSecretsAbsent(t, body)
	assertAllQueriesIncludeShared(t, fake.queries())

	// The figures query is the overview's 7-day board query.
	q := fake.queries()[0]
	require.Equal(t, []int64{recipientSharedBoardID}, q.GetFilter().GetBoardIds())
}

func TestRecipientSharedBoard_FriendTabsForcedToOverview(t *testing.T) {
	for _, tab := range []string{"edit", "history", "sensor-history"} {
		t.Run(tab, func(t *testing.T) {
			fake := newRecipientSharedBoardFake(true)
			app := recipientSharedApp(fake)

			rec := recipientSharedGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", tab))
			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()

			assert.Contains(t, body, "canopy-temp")
			assert.Contains(t, body, "Average", "a friend always lands on the overview")
			assertNoRecipientSharedOwnerControls(t, body)
			assertRecipientSharedOwnerSecretsAbsent(t, body)
		})
	}
}

func TestRecipientSharedBoard_FriendBoardsListMarksOwner(t *testing.T) {
	fake := newRecipientSharedBoardFake(true)
	app := recipientSharedApp(fake)

	rec := recipientSharedGet(t, app, app.handleBoards, httptest.NewRequest(http.MethodGet, "/boards", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	for _, want := range []string{
		recipientSharedOwnBoardName,
		recipientSharedBoardName,
		"shared by " + recipientSharedOwnerName,
		`href="/boards/7"`,
	} {
		assert.Contains(t, body, want)
	}
	assertRecipientSharedOwnerSecretsAbsent(t, body)
	reqs := fake.listBoardsRequests()
	require.Len(t, reqs, 1)
	assert.True(t, reqs[0].GetIncludeShared(), "boards list must ask for shared boards")
}

func TestRecipientSharedBoard_FriendDashboardsMarkOwner(t *testing.T) {
	t.Run("board dashboard", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleBoardDashboard, newBoardDashboardReq("/boards/7/dashboard?sensors=all", "7"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()

		assert.Contains(t, body, "canopy-temp")
		assert.Contains(t, body, "shared by "+recipientSharedOwnerName)
		// The inactive shared sensor is named with its owner in the toggle.
		assert.Contains(t, body, "soil-temp")
		assertRecipientSharedOwnerSecretsAbsent(t, body)
		assertAllQueriesIncludeShared(t, fake.queries())
		assertAllListSensorsIncludeShared(t, fake.listSensorsRequests())
	})

	t.Run("sensor type picker", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleSensorTypePicker, httptest.NewRequest(http.MethodGet, "/dashboards/types", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), `href="/dashboards/types/temperature"`)
		reqs := fake.listSensorTypesRequests()
		require.Len(t, reqs, 1)
		assert.True(t, reqs[0].GetIncludeShared(), "type picker must ask for shared types")
	})

	t.Run("sensor type dashboard", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)

		req := httptest.NewRequest(http.MethodGet, "/dashboards/types/temperature", nil)
		req.SetPathValue("sensor_type", "temperature")
		rec := recipientSharedGet(t, app, app.handleSensorTypeDashboard, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()

		assert.Contains(t, body, "canopy-temp")
		assert.Contains(t, body, "shared by "+recipientSharedOwnerName)
		// A shared sensor with no readings is listed as silent, marked with
		// its owner, without its location.
		assert.Contains(t, body, "canopy-humidity")
		assertRecipientSharedOwnerSecretsAbsent(t, body)
		assertAllQueriesIncludeShared(t, fake.queries())
		assertAllListSensorsIncludeShared(t, fake.listSensorsRequests())
	})

	t.Run("location dashboard", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleLocationDashboard, newLocationDashboardRequest("42", ""))
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()

		assert.Contains(t, body, "canopy-temp")
		assert.Contains(t, body, "shared by "+recipientSharedOwnerName)
		assert.Contains(t, body, "canopy-humidity")
		assertRecipientSharedOwnerSecretsAbsent(t, body)
		assertAllQueriesIncludeShared(t, fake.queries())
		assertAllListSensorsIncludeShared(t, fake.listSensorsRequests())
	})
}

func TestRecipientSharedBoard_FriendTimelineAndSensorHistory(t *testing.T) {
	t.Run("sensor timeline", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleSensorTimeline, newBoardDetailRequest("7"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()

		assert.Contains(t, body, "canopy-temp")
		assert.Contains(t, body, "Shared by "+recipientSharedOwnerName+".")
		assert.Contains(t, body, `/sensors/10/history?`)
		assert.NotContains(t, body, "Wiring")
		assert.NotContains(t, body, "Location")
		assertRecipientSharedOwnerSecretsAbsent(t, body)
	})

	t.Run("sensor history", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)

		req := httptest.NewRequest(http.MethodGet, "/sensors/10/history?sensor_name=canopy-temp&board_id=7", nil)
		req.SetPathValue("sensor_id", "10")
		rec := recipientSharedGet(t, app, app.handleSensorHistory, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()

		// The shared series is plotted with its owner named, and the overlay
		// picker lists the other shared sensor with its owner.
		assert.Contains(t, body, "canopy-temp · shared by "+recipientSharedOwnerName)
		assert.Contains(t, body, "soil-temp · shared by "+recipientSharedOwnerName)
		assertRecipientSharedOwnerSecretsAbsent(t, body)
		assertAllQueriesIncludeShared(t, fake.queries())
	})
}

func TestRecipientSharedBoard_OwnerEmailNeverRendered(t *testing.T) {
	fake := newRecipientSharedBoardFake(true)
	fake.leakOwnerContact.Store(true)
	app := recipientSharedApp(fake)

	detail := recipientSharedGet(t, app, app.handleBoardDetail, newBoardDetailRequest("7"))
	require.Equal(t, http.StatusOK, detail.Code)
	assert.Contains(t, detail.Body.String(), recipientSharedOwnerName)
	assert.NotContains(t, detail.Body.String(), recipientSharedOwnerEmail)

	list := recipientSharedGet(t, app, app.handleBoards, httptest.NewRequest(http.MethodGet, "/boards", nil))
	require.Equal(t, http.StatusOK, list.Code)
	assert.Contains(t, list.Body.String(), recipientSharedOwnerName)
	assert.NotContains(t, list.Body.String(), recipientSharedOwnerEmail)
}

// --- former friend ------------------------------------------------------------

func TestRecipientSharedBoard_FormerFriendSeesNothing(t *testing.T) {
	t.Run("board detail is nonexistent", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleBoardDetail, newBoardDetailRequest("7"))
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.NotContains(t, rec.Body.String(), recipientSharedBoardName)
	})

	t.Run("board timeline is nonexistent", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleSensorTimeline, newBoardDetailRequest("7"))
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.NotContains(t, rec.Body.String(), "canopy-temp")
	})

	t.Run("board dashboard is nonexistent", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleBoardDashboard, newBoardDashboardReq("/boards/7/dashboard", "7"))
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.NotContains(t, rec.Body.String(), "canopy-temp")
	})

	t.Run("sensor history is nonexistent", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		req := httptest.NewRequest(http.MethodGet, "/sensors/10/history?sensor_name=canopy-temp&board_id=7", nil)
		req.SetPathValue("sensor_id", "10")
		rec := recipientSharedGet(t, app, app.handleSensorHistory, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.NotContains(t, rec.Body.String(), "canopy-temp")
	})

	t.Run("boards list drops the board", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleBoards, httptest.NewRequest(http.MethodGet, "/boards", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, recipientSharedOwnBoardName)
		assert.NotContains(t, body, recipientSharedBoardName)
		assert.NotContains(t, body, recipientSharedOwnerName)
		assert.NotContains(t, body, "shared by")
	})

	t.Run("sensor type picker drops the shared type", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleSensorTypePicker, httptest.NewRequest(http.MethodGet, "/dashboards/types", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		assert.NotContains(t, rec.Body.String(), `href="/dashboards/types/temperature"`)
	})

	t.Run("sensor type dashboard shows nothing shared", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		req := httptest.NewRequest(http.MethodGet, "/dashboards/types/temperature", nil)
		req.SetPathValue("sensor_type", "temperature")
		rec := recipientSharedGet(t, app, app.handleSensorTypeDashboard, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.NotContains(t, body, "canopy-temp")
		assert.NotContains(t, body, recipientSharedOwnerName)
		assert.NotContains(t, body, "dashboard-chart-card")
	})

	t.Run("location dashboard shows nothing shared", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleLocationDashboard, newLocationDashboardRequest("42", ""))
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.NotContains(t, body, "canopy-temp")
		assert.NotContains(t, body, recipientSharedOwnerName)
		assert.NotContains(t, body, "shared by")
	})

	t.Run("home leaks nothing", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(false)
		app := recipientSharedApp(fake)

		rec := recipientSharedGet(t, app, app.handleHome, httptest.NewRequest(http.MethodGet, "/", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.NotContains(t, body, recipientSharedBoardName)
		assert.NotContains(t, body, recipientSharedOwnerName)
	})
}

// --- live stream --------------------------------------------------------------

func TestRecipientSharedBoard_LiveStreamCoversWithdrawal(t *testing.T) {
	fake := newRecipientSharedBoardFake(true)
	transport := boardEventsFake{handler: make(chan rmq.MessageHandler, 1)}
	hub := htmxsse.NewHub(func(context.Context) (htmxsse.Transport, error) { return transport, nil }, htmxsse.DefaultConfig())
	srv := newLiveServer(t, fake, hub)

	// A friend asking for the owner-only sensor-changes stream gets the
	// limited overview instead.
	frames := openStream(t, srv.URL+"/boards/7/events?tab=sensor-history")
	first := nextFrame(t, frames, 2*time.Second)
	for _, want := range []string{"canopy-temp", "21.5 °C", "Last reading 2026-12-20 07:00", "Stale", "Average"} {
		assert.Contains(t, first, want)
	}
	assertNoRecipientSharedOwnerControls(t, first)
	assertRecipientSharedOwnerSecretsAbsent(t, first)

	deliver := <-transport.handler
	// While the share is open, a board event pushes the same limited view.
	require.NoError(t, deliver(context.Background(), rmq.Message{RoutingKey: sensorchange.BoardEventTopic(recipientSharedBoardID)}))
	pushed := nextFrame(t, frames, 2*time.Second)
	assert.Contains(t, pushed, "canopy-temp")
	assertNoRecipientSharedOwnerControls(t, pushed)
	assertRecipientSharedOwnerSecretsAbsent(t, pushed)

	// Once the share ends, the next update sends no more board content and
	// the stream closes.
	fake.shared.Store(false)
	require.NoError(t, deliver(context.Background(), rmq.Message{RoutingKey: sensorchange.BoardEventTopic(recipientSharedBoardID)}))
	for _, frame := range drainUntilStreamEnds(t, frames, 2*time.Second) {
		assert.NotContains(t, frame, "canopy-temp")
		assert.NotContains(t, frame, "Alice Greenhouse")
	}

	// The board page and its stream now look nonexistent.
	pageResp, err := http.Get(srv.URL + "/boards/7")
	require.NoError(t, err)
	defer pageResp.Body.Close()
	assert.Equal(t, http.StatusNotFound, pageResp.StatusCode)

	streamResp, err := http.Get(srv.URL + "/boards/7/events")
	require.NoError(t, err)
	defer streamResp.Body.Close()
	assert.Equal(t, http.StatusNotFound, streamResp.StatusCode)
	assert.NotEqual(t, "text/event-stream", streamResp.Header.Get("Content-Type"))
}

func TestRecipientSharedBoard_FormerFriendStreamNeverOpens(t *testing.T) {
	fake := newRecipientSharedBoardFake(false)
	var attached atomic.Int32
	hub := htmxsse.NewHub(func(context.Context) (htmxsse.Transport, error) {
		attached.Add(1)
		return idleTransport{}, nil
	}, htmxsse.DefaultConfig())
	srv := newLiveServer(t, fake, hub)

	resp, err := http.Get(srv.URL + "/boards/7/events")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.NotEqual(t, "text/event-stream", resp.Header.Get("Content-Type"))
	assert.Zero(t, attached.Load())
}

// --- direct writes refused ----------------------------------------------------

func TestRecipientSharedBoard_DirectWritesRefusedWithNothingChanged(t *testing.T) {
	t.Run("rename", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)
		form := url.Values{"name": {"Hijacked"}}
		req := httptest.NewRequest(http.MethodPost, "/boards/7/rename", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("board_id", "7")

		rec := recipientSharedGet(t, app, app.handleRenameBoard, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, html.UnescapeString(body), recipientSharedWriteRefusal)
		assert.Contains(t, body, recipientSharedBoardName)
		assert.NotContains(t, body, "Hijacked")
		assert.Equal(t, []string{"RenameBoard"}, fake.writeAttempts())
		name, released, sharedWith := fake.boardState()
		assert.Equal(t, recipientSharedBoardName, name)
		assert.False(t, released)
		assert.Empty(t, sharedWith)
	})

	t.Run("release", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)
		form := url.Values{"confirm": {"1"}}
		req := httptest.NewRequest(http.MethodPost, "/boards/7/release", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("board_id", "7")

		rec := recipientSharedGet(t, app, app.handleReleaseBoard, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, recipientSharedNotOwnerMsg, loc.Query().Get("release_error"))
		assert.Equal(t, []string{"ReleaseBoard"}, fake.writeAttempts())
		_, released, _ := fake.boardState()
		assert.False(t, released)
	})

	t.Run("place sensor", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)
		form := url.Values{"board_id": {"7"}, "region_id": {"42"}}
		req := httptest.NewRequest(http.MethodPost, "/sensors/10/place", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.SetPathValue("sensor_id", "10")

		rec := recipientSharedGet(t, app, app.handlePlaceSensor, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, recipientSharedNotOwnerMsg)
		assert.NotContains(t, body, "<form")
		assert.Equal(t, []string{"PlaceSensor"}, fake.writeAttempts())
	})

	t.Run("recorded region", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)
		form := url.Values{"region_id": {"42"}}
		req := httptest.NewRequest(http.MethodPost, "/boards/7/region", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("board_id", "7")

		rec := recipientSharedGet(t, app, app.handleSetBoardRegion, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, recipientSharedNotOwnerMsg, loc.Query().Get("region_error"))
		assert.Equal(t, []string{"SetBoardRegion"}, fake.writeAttempts())
	})

	t.Run("share board", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)
		form := url.Values{"recipient_email": {"bob@example.test"}}
		req := httptest.NewRequest(http.MethodPost, "/boards/7/share", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("board_id", "7")

		rec := recipientSharedGet(t, app, app.handleShareBoard, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "Only the board's owner can share it.", loc.Query().Get("share_error"))
		assert.Equal(t, []string{"ShareBoard"}, fake.writeAttempts())
		_, _, sharedWith := fake.boardState()
		assert.Empty(t, sharedWith)
	})

	t.Run("approve release", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)
		form := url.Values{"release_id": {"3"}, "tab": {"history"}}
		req := httptest.NewRequest(http.MethodPost, "/boards/7/firmware/approve", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("board_id", "7")

		rec := recipientSharedGet(t, app, app.handleApproveRelease, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, recipientSharedNotOwnerMsg, loc.Query().Get("firmware_error"))
		assert.Equal(t, []string{"ApproveRelease"}, fake.writeAttempts())
	})

	t.Run("retire sensor", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)
		form := url.Values{"board_id": {"7"}}
		req := httptest.NewRequest(http.MethodPost, "/sensors/10/retire", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("sensor_id", "10")

		rec := recipientSharedGet(t, app, app.handleRetireSensor, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, recipientSharedNotOwnerMsg, loc.Query().Get("retire_error"))
		assert.Equal(t, []string{"RetireSensor"}, fake.writeAttempts())
	})

	t.Run("add chip", func(t *testing.T) {
		fake := newRecipientSharedBoardFake(true)
		app := recipientSharedApp(fake)
		form := url.Values{"chip_type": {"1"}, "i2c_address_1": {"68"}}
		req := httptest.NewRequest(http.MethodPost, "/boards/7/chips", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.SetPathValue("board_id", "7")

		rec := recipientSharedGet(t, app, app.handleAddChip, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, "Add a sensor chip")
		assert.NotContains(t, body, "<form")
		assert.NotContains(t, body, "<select")
		assert.Equal(t, []string{"AddSensorChip"}, fake.writeAttempts())
	})
}
