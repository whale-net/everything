package main

// Web UI household-sharing matrix (M17-08): owner, household member helping
// run a shared board, location-only viewer, friend and former member against
// every household-facing page and control. One fake stands in for leaflab-api
// and swaps the caller's standing; the UI adds no access filtering of its own,
// so each test asserts what the page shows and what reaches the API.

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

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/htmxsse"
	"github.com/whale-net/everything/libs/go/rmq"
)

const (
	hmBoardID    = int64(7)
	hmOwnBoardID = int64(21)

	hmSensorID          = int64(10)
	hmNotSharedSensorID = int64(11)
	hmBenchSensorID     = int64(12)

	hmSharedRegionID    = int64(42)
	hmNotSharedRegionID = int64(43)
	hmBenchRegionID     = int64(44)
	hmOwnRegionID       = int64(88)

	hmDeviceID        = "leaflab-matrix0007"
	hmBoardName       = "Garden Shed"
	hmOwnerName       = "Alice Owner"
	hmOwnerEmail      = "alice.owner@private.test"
	hmMemberName      = "Bob Member"
	hmOwnBoardName    = "My Porch"
	hmOwnRegionName   = "My Garden"
	hmSharedRegion    = "Greenhouse"
	hmBenchRegion     = "Greenhouse Bench"
	hmNotSharedRegion = "Attic"

	hmBoardHouseholdShareID    = int64(61)
	hmLocationHouseholdShareID = int64(62)

	// hmOwnerOnlyRefusalPrefix is how leaflab-api words a refusal of an action
	// that stays with the shared item's owner (M17-07).
	hmOwnerOnlyRefusalPrefix = "this action belongs to the owner: "

	// hmBoardShareConfirm is the board Share panel's household confirmation.
	hmBoardShareConfirm = "Share Garden Shed with your household? Members will be able to change the board, including through their agents. People who join the household later can also change it. A view-only friend share is also available and shows less than the household view."
	// hmLocationShareConfirm is the location Share panel's household confirmation.
	hmLocationShareConfirm = "Share Greenhouse with your household? The share is view-only and shows only the readings taken there."
)

func hmTime() time.Time {
	return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
}

// householdMatrixFake answers as leaflab-api does for one caller's standing.
// A closed accessOpen means the caller's household access ended: shared boards
// and locations answer NotFound and drop out of every list.
type householdMatrixFake struct {
	leaflabapipb.LeafLabAPIClient

	mu sync.Mutex

	// The caller's standing.
	owned         bool
	access        string // "change" for a household member, "view" for a friend
	locationOnly  bool   // only a location is shared with the caller's household
	hasHousehold  bool
	callerManager bool

	// What the owner has shared with their household (owner side).
	boardSharedToHousehold    bool
	locationSharedToHousehold bool

	accessOpen       atomic.Bool
	leakOwnerContact atomic.Bool

	writes []string
}

func newHMOwnerFake() *householdMatrixFake {
	f := &householdMatrixFake{owned: true, hasHousehold: true, callerManager: true}
	f.accessOpen.Store(true)
	return f
}

// newHMOwnerSharingFake is an owner who already shares board 7 and location 42
// with their household.
func newHMOwnerSharingFake() *householdMatrixFake {
	f := newHMOwnerFake()
	f.boardSharedToHousehold = true
	f.locationSharedToHousehold = true
	return f
}

func newHMOwnerNoHouseholdFake() *householdMatrixFake {
	f := newHMOwnerFake()
	f.hasHousehold = false
	f.callerManager = false
	return f
}

func newHMMemberFake() *householdMatrixFake {
	f := &householdMatrixFake{access: "change", hasHousehold: true}
	f.accessOpen.Store(true)
	return f
}

func newHMFriendFake() *householdMatrixFake {
	f := &householdMatrixFake{access: "view"}
	f.accessOpen.Store(true)
	return f
}

func newHMLocationViewerFake() *householdMatrixFake {
	f := &householdMatrixFake{access: "view", locationOnly: true, hasHousehold: true}
	f.accessOpen.Store(true)
	return f
}

func newHMFormerMemberFake() *householdMatrixFake {
	f := &householdMatrixFake{access: "change"}
	f.accessOpen.Store(false)
	return f
}

func hmApp(fake *householdMatrixFake) *App {
	return &App{api: &LeafLabClient{api: fake}}
}

func (f *householdMatrixFake) recordWrite(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, name)
}

func (f *householdMatrixFake) writeAttempts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.writes))
	copy(out, f.writes)
	return out
}

// ownerOnly records the attempt and refuses it the way leaflab-api does for an
// action that stays with the shared item's owner.
func (f *householdMatrixFake) ownerOnly(name string) error {
	f.recordWrite(name)
	return status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+name)
}

func (f *householdMatrixFake) sharedLocationVisible() bool {
	return f.accessOpen.Load() && (f.access == "change" || f.locationOnly)
}

func (f *householdMatrixFake) ownerContact() *leaflabapipb.LeafLabUser {
	if !f.leakOwnerContact.Load() {
		return nil
	}
	return &leaflabapipb.LeafLabUser{DisplayName: hmOwnerName, PreferredUsername: "alice", Email: hmOwnerEmail}
}

// hmBoardSensor is one sensor of board 7; wiring is disclosed to whoever reads
// the board as its owner does (its owner and a household member).
func hmBoardSensor(sensorID int64, name string, regionID int64, regionName string, placedNotShared, wiring bool) *leaflabapipb.SensorDetail {
	t0 := hmTime()
	s := &leaflabapipb.SensorDetail{
		SensorId:       sensorID,
		SensorName:     name,
		SensorTypeName: "Temperature",
		Unit:           "°C",
		ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING,
		State:          leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
		LastHeard:      timestamppb.New(t0),
		LatestReading: &leaflabapipb.LatestReading{
			Value: 21.5, Valid: true, RecordedAt: timestamppb.New(t0),
		},
		PlacedSomewhereNotShared: placedNotShared,
	}
	if regionID > 0 {
		id := regionID
		s.RegionId = &id
		s.RegionName = regionName
	}
	if wiring {
		address := uint32(0x44)
		s.ChipType = configpb.ChipType_CHIP_TYPE_SHT3X
		s.I2CAddress = &address
		s.MuxPath = []*configpb.MuxHop{{MuxAddress: 0x70, MuxChannel: 3}}
	}
	return s
}

func hmBoardChange(actor, kind, summary string, apiKey bool) *leaflabapipb.BoardChange {
	return &leaflabapipb.BoardChange{
		BoardId:          hmBoardID,
		ActorDisplayName: actor,
		ByApiKey:         apiKey,
		ChangedAt:        timestamppb.New(hmTime()),
		ChangeKind:       kind,
		Summary:          summary,
	}
}

func (f *householdMatrixFake) GetBoardDetail(_ context.Context, in *leaflabapipb.GetBoardDetailRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	switch in.GetBoardId() {
	case hmOwnBoardID:
		return &leaflabapipb.GetBoardDetailResponse{
			BoardId: hmOwnBoardID, DeviceId: "leaflab-matrix0021", BoardName: hmOwnBoardName,
			OwnedByCaller: true,
			Sensors: []*leaflabapipb.SensorDetail{
				hmBoardSensor(91, "porch-temp", hmOwnRegionID, hmOwnRegionName, false, true),
			},
		}, nil
	case hmBoardID:
	default:
		return nil, status.Error(codes.NotFound, "board not found")
	}
	if f.locationOnly || !f.accessOpen.Load() {
		return nil, status.Error(codes.NotFound, "board not found")
	}
	detail := &leaflabapipb.GetBoardDetailResponse{
		BoardId:          hmBoardID,
		DeviceId:         hmDeviceID,
		BoardName:        hmBoardName,
		OwnedByCaller:    f.owned,
		AccessLevel:      f.access,
		OwnerDisplayName: hmOwnerName,
		Owner:            f.ownerContact(),
		Online:           true,
		LastChange:       hmBoardChange(hmMemberName, "board_rename", "Renamed the board to Garden Shed", false),
		RecentChanges: []*leaflabapipb.BoardChange{
			hmBoardChange(hmMemberName, "board_rename", "Renamed the board to Garden Shed", false),
			hmBoardChange(hmOwnerName, "sensor_add", "Added a sensor", true),
		},
	}
	switch {
	case f.owned:
		regionID := hmSharedRegionID
		detail.RecordedRegionId = &regionID
		detail.RecordedRegionName = hmSharedRegion
		detail.Sensors = []*leaflabapipb.SensorDetail{
			hmBoardSensor(hmSensorID, "canopy-temp", hmSharedRegionID, hmSharedRegion, false, true),
			hmBoardSensor(hmNotSharedSensorID, "soil-temp", hmNotSharedRegionID, hmNotSharedRegion, false, true),
			hmBoardSensor(hmBenchSensorID, "bench-humidity", hmBenchRegionID, hmBenchRegion, false, true),
		}
	case f.access == "change":
		// The board sits in the owner's unshared location: its name is withheld
		// and it shows as placed somewhere not shared.
		detail.PlacedSomewhereNotShared = true
		detail.Sensors = []*leaflabapipb.SensorDetail{
			hmBoardSensor(hmSensorID, "canopy-temp", hmSharedRegionID, hmSharedRegion, false, true),
			hmBoardSensor(hmNotSharedSensorID, "soil-temp", 0, "", true, true),
			hmBoardSensor(hmBenchSensorID, "bench-humidity", hmBenchRegionID, hmBenchRegion, false, true),
		}
	default:
		// A friend sees no location at all.
		detail.Sensors = []*leaflabapipb.SensorDetail{
			hmBoardSensor(hmSensorID, "canopy-temp", 0, "", false, false),
			hmBoardSensor(hmNotSharedSensorID, "soil-temp", 0, "", false, false),
			hmBoardSensor(hmBenchSensorID, "bench-humidity", 0, "", false, false),
		}
	}
	return detail, nil
}

func hmOwnBoardWithState() *leaflabapipb.BoardWithState {
	return &leaflabapipb.BoardWithState{
		BoardId:        hmOwnBoardID,
		DeviceId:       "leaflab-matrix0021",
		BoardName:      hmOwnBoardName,
		OwnedByCaller:  true,
		ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING,
	}
}

func (f *householdMatrixFake) ListBoardsWithState(_ context.Context, in *leaflabapipb.ListBoardsWithStateRequest, _ ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	boards := []*leaflabapipb.BoardWithState{hmOwnBoardWithState()}
	if in.GetIncludeShared() && !f.locationOnly && f.accessOpen.Load() && !f.owned {
		boards = append(boards, &leaflabapipb.BoardWithState{
			BoardId:                  hmBoardID,
			DeviceId:                 hmDeviceID,
			BoardName:                hmBoardName,
			OwnedByCaller:            false,
			OwnerDisplayName:         hmOwnerName,
			AccessLevel:              f.access,
			ReportingState:           leaflabapipb.ReportingState_REPORTING_STATE_STALE,
			LastReadingAt:            timestamppb.New(hmTime()),
			PlacedSomewhereNotShared: f.access == "change",
		})
	}
	return &leaflabapipb.ListBoardsWithStateResponse{Boards: boards}, nil
}

func hmSeries(sensorID int64, sensorName, access string) *leaflabapipb.ReadingSeries {
	t0 := hmTime()
	return &leaflabapipb.ReadingSeries{
		SensorId:         sensorID,
		Label:            sensorName,
		SensorName:       sensorName,
		BoardId:          hmBoardID,
		BoardName:        hmBoardName,
		SensorType:       "temperature",
		Unit:             "°C",
		AccessLevel:      access,
		OwnerDisplayName: hmOwnerName,
		Points: []*leaflabapipb.SeriesPoint{{
			Time: timestamppb.New(t0), Average: 21.5, Min: 20.2, Max: 22.8, Count: 1,
			MinTime: timestamppb.New(t0), MaxTime: timestamppb.New(t0),
		}},
	}
}

func (f *householdMatrixFake) QueryReadings(_ context.Context, in *leaflabapipb.QueryReadingsRequest, _ ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	filter := in.GetFilter()
	t0 := hmTime()
	open := f.accessOpen.Load()

	switch {
	case len(filter.GetBoardIds()) > 0:
		if len(filter.GetBoardIds()) == 1 && filter.GetBoardIds()[0] == hmOwnBoardID {
			return &leaflabapipb.QueryReadingsResponse{
				From: timestamppb.New(t0.Add(-7 * 24 * time.Hour)), To: timestamppb.New(t0),
				TimeZone: "America/New_York",
				Series:   []*leaflabapipb.ReadingSeries{hmOwnSeries()},
			}, nil
		}
		if !open || f.locationOnly {
			return nil, status.Error(codes.NotFound, "board not found")
		}
		access := f.access
		if f.owned {
			access = "change"
		}
		return &leaflabapipb.QueryReadingsResponse{
			From: timestamppb.New(t0.Add(-7 * 24 * time.Hour)), To: timestamppb.New(t0),
			TimeZone: "America/New_York",
			Series: []*leaflabapipb.ReadingSeries{
				hmSeries(hmSensorID, "canopy-temp", access),
				hmSeries(hmBenchSensorID, "bench-humidity", access),
			},
		}, nil
	case len(filter.GetSensorIds()) > 0:
		if !open {
			return nil, status.Error(codes.NotFound, "sensor not found")
		}
		access := f.access
		if f.owned {
			access = "change"
		}
		var series []*leaflabapipb.ReadingSeries
		for _, id := range filter.GetSensorIds() {
			switch id {
			case hmSensorID:
				series = append(series, hmSeries(id, "canopy-temp", access))
			case hmBenchSensorID:
				series = append(series, hmSeries(id, "bench-humidity", access))
			}
		}
		return &leaflabapipb.QueryReadingsResponse{
			From: timestamppb.New(t0.Add(-24 * time.Hour)), To: timestamppb.New(t0),
			TimeZone: "America/New_York", Series: series,
		}, nil
	case len(filter.GetRegionIds()) > 0:
		if !open {
			return &leaflabapipb.QueryReadingsResponse{TimeZone: "America/New_York"}, nil
		}
		if in.GetGrouping() == leaflabapipb.Grouping_GROUPING_AVERAGE {
			return &leaflabapipb.QueryReadingsResponse{
				TimeZone: "America/New_York",
				Series: []*leaflabapipb.ReadingSeries{{
					Label: "temperature average", SensorType: "temperature", Unit: "°C",
					Points: []*leaflabapipb.SeriesPoint{{Time: timestamppb.New(t0), Average: 21.5, Min: 20.2, Max: 22.8, Count: 2}},
				}},
			}, nil
		}
		return &leaflabapipb.QueryReadingsResponse{
			TimeZone: "America/New_York",
			Series:   []*leaflabapipb.ReadingSeries{hmSeries(hmSensorID, "canopy-temp", f.access)},
		}, nil
	case len(filter.GetSensorTypes()) > 0:
		if !open {
			return &leaflabapipb.QueryReadingsResponse{}, nil
		}
		return &leaflabapipb.QueryReadingsResponse{
			TimeZone: "America/New_York",
			Series:   []*leaflabapipb.ReadingSeries{hmSeries(hmSensorID, "canopy-temp", f.access)},
		}, nil
	default:
		return &leaflabapipb.QueryReadingsResponse{}, nil
	}
}

func hmOwnSeries() *leaflabapipb.ReadingSeries {
	s := hmSeries(91, "porch-temp", "change")
	s.BoardId = hmOwnBoardID
	s.BoardName = hmOwnBoardName
	s.OwnerDisplayName = ""
	return s
}

func hmSummary(sensorID int64, name string, regionID int64, path string, placedNotShared bool, access string) *leaflabapipb.SensorSummary {
	s := &leaflabapipb.SensorSummary{
		SensorId:                 sensorID,
		SensorName:               name,
		BoardId:                  hmBoardID,
		BoardName:                hmBoardName,
		SensorType:               "temperature",
		Unit:                     "°C",
		CurrentLocationPath:      path,
		State:                    leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
		LastHeard:                timestamppb.New(hmTime()),
		OwnerDisplayName:         hmOwnerName,
		AccessLevel:              access,
		PlacedSomewhereNotShared: placedNotShared,
	}
	if regionID > 0 {
		id := regionID
		s.RegionId = &id
	}
	return s
}

func (f *householdMatrixFake) ListSensors(_ context.Context, in *leaflabapipb.ListSensorsRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error) {
	access := f.access
	if f.owned {
		access = "change"
	}
	switch {
	case in.RegionId != nil:
		switch {
		case in.GetRegionId() == hmOwnRegionID:
			return &leaflabapipb.ListSensorsResponse{Sensors: []*leaflabapipb.SensorSummary{{
				SensorId: 91, SensorName: "porch-temp", BoardId: hmOwnBoardID, BoardName: hmOwnBoardName,
				SensorType: "temperature", Unit: "°C", State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
			}}}, nil
		case in.GetRegionId() == hmSharedRegionID && (f.sharedLocationVisible() || f.owned):
			return &leaflabapipb.ListSensorsResponse{Sensors: []*leaflabapipb.SensorSummary{
				hmSummary(hmSensorID, "canopy-temp", hmSharedRegionID, hmSharedRegion, false, access),
				hmSummary(hmBenchSensorID, "bench-humidity", hmBenchRegionID, hmSharedRegion+"/"+hmBenchRegion, false, access),
			}}, nil
		default:
			return nil, status.Error(codes.NotFound, "region not found")
		}
	case in.BoardId != nil:
		if in.GetBoardId() == hmOwnBoardID {
			return &leaflabapipb.ListSensorsResponse{Sensors: []*leaflabapipb.SensorSummary{{
				SensorId: 91, SensorName: "porch-temp", BoardId: hmOwnBoardID, BoardName: hmOwnBoardName,
				SensorType: "temperature", Unit: "°C", State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
			}}}, nil
		}
		if in.GetBoardId() != hmBoardID || f.locationOnly || !f.accessOpen.Load() {
			return &leaflabapipb.ListSensorsResponse{}, nil
		}
		placeholder, notShared := "", false
		switch {
		case f.owned:
			placeholder = hmNotSharedRegion
		case f.access == "change":
			notShared = true
		}
		return &leaflabapipb.ListSensorsResponse{Sensors: []*leaflabapipb.SensorSummary{
			hmSummary(hmSensorID, "canopy-temp", hmSharedRegionID, hmSharedRegion, false, access),
			hmSummary(hmNotSharedSensorID, "soil-temp", hmNotSharedRegionID, placeholder, notShared, access),
			hmSummary(hmBenchSensorID, "bench-humidity", hmBenchRegionID, hmBenchRegion, false, access),
		}}, nil
	case in.SensorType != nil:
		if in.GetSensorType() != "temperature" {
			return &leaflabapipb.ListSensorsResponse{}, nil
		}
		if f.owned {
			return &leaflabapipb.ListSensorsResponse{Sensors: []*leaflabapipb.SensorSummary{{
				SensorId: 91, SensorName: "porch-temp", BoardId: hmOwnBoardID, BoardName: hmOwnBoardName,
				SensorType: "temperature", Unit: "°C", State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
			}}}, nil
		}
		if !f.accessOpen.Load() {
			return &leaflabapipb.ListSensorsResponse{}, nil
		}
		return &leaflabapipb.ListSensorsResponse{Sensors: []*leaflabapipb.SensorSummary{
			hmSummary(hmSensorID, "canopy-temp", hmSharedRegionID, hmSharedRegion, false, access),
			hmSummary(hmBenchSensorID, "bench-humidity", hmBenchRegionID, hmBenchRegion, false, access),
		}}, nil
	default:
		return &leaflabapipb.ListSensorsResponse{}, nil
	}
}

func (f *householdMatrixFake) ListSensorTypes(_ context.Context, in *leaflabapipb.ListSensorTypesRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSensorTypesResponse, error) {
	if !in.GetIncludeShared() || !f.accessOpen.Load() {
		return &leaflabapipb.ListSensorTypesResponse{}, nil
	}
	return &leaflabapipb.ListSensorTypesResponse{SensorTypes: []string{"temperature"}}, nil
}

func (f *householdMatrixFake) ListChipTypes(context.Context, *leaflabapipb.ListChipTypesRequest, ...grpc.CallOption) (*leaflabapipb.ListChipTypesResponse, error) {
	return &leaflabapipb.ListChipTypesResponse{ChipTypes: []*leaflabapipb.ChipTypeInfo{{
		ChipType:     configpb.ChipType_CHIP_TYPE_SHT3X,
		Name:         "SHT3x",
		Measurements: []*leaflabapipb.ChipMeasurement{{SensorType: firmwarepb.SensorType(1), Name: "Temperature"}},
		Addresses: []*leaflabapipb.ChipAddress{
			{I2CAddress: 0x44, IsDefault: true, AddrConfig: "ADDR=GND"},
			{I2CAddress: 0x45, AddrConfig: "ADDR=VDD"},
		},
	}}}, nil
}

func (f *householdMatrixFake) ListSensorChanges(context.Context, *leaflabapipb.ListSensorChangesRequest, ...grpc.CallOption) (*leaflabapipb.ListSensorChangesResponse, error) {
	return &leaflabapipb.ListSensorChangesResponse{}, nil
}

func (f *householdMatrixFake) GetSensorWiringHistory(context.Context, *leaflabapipb.GetSensorWiringHistoryRequest, ...grpc.CallOption) (*leaflabapipb.GetSensorWiringHistoryResponse, error) {
	return &leaflabapipb.GetSensorWiringHistoryResponse{}, nil
}

func (f *householdMatrixFake) GetBoardFirmwareStatus(context.Context, *leaflabapipb.GetBoardFirmwareStatusRequest, ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareStatusResponse, error) {
	needed := &leaflabapipb.FirmwareRelease{ReleaseId: 3, BuildNumber: 43}
	return &leaflabapipb.GetBoardFirmwareStatusResponse{
		Reported:              true,
		RunningBuild:          41,
		ApprovableReleases:    []*leaflabapipb.FirmwareRelease{needed},
		ApprovalNeededRelease: needed,
	}, nil
}

func (f *householdMatrixFake) GetBoardFirmwareHistory(context.Context, *leaflabapipb.GetBoardFirmwareHistoryRequest, ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareHistoryResponse, error) {
	return &leaflabapipb.GetBoardFirmwareHistoryResponse{Releases: []*leaflabapipb.BoardFirmwareHistoryEntry{{
		Release:    &leaflabapipb.FirmwareRelease{ReleaseId: 3, BuildNumber: 43},
		Approvable: true,
	}}}, nil
}

func (f *householdMatrixFake) GetBoardSensorTimeline(_ context.Context, in *leaflabapipb.GetBoardSensorTimelineRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardSensorTimelineResponse, error) {
	if in.GetBoardId() != hmBoardID || f.locationOnly || !f.accessOpen.Load() {
		return nil, status.Error(codes.NotFound, "board not found")
	}
	t0 := hmTime()
	address := uint32(0x44)
	return &leaflabapipb.GetBoardSensorTimelineResponse{
		DeviceId:         hmDeviceID,
		BoardName:        hmBoardName,
		OwnerDisplayName: hmOwnerName,
		AccessLevel:      f.access,
		Sensors: []*leaflabapipb.SensorTimelineRow{{
			SensorId: hmSensorID, SensorName: "canopy-temp", SensorTypeName: "Temperature", Unit: "°C",
			RegionName: hmSharedRegion,
			State:      leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
			LastHeard:  timestamppb.New(t0),
			Periods: []*leaflabapipb.SensorTimelinePeriod{{
				SensorName: "canopy-temp", RegionName: hmSharedRegion, I2CAddress: &address,
				Start: timestamppb.New(t0.Add(-2 * time.Hour)),
				End:   timestamppb.New(t0.Add(-time.Hour)),
			}, {
				SensorName: "canopy-temp",
				Start:      timestamppb.New(t0.Add(-time.Hour)),
			}},
		}},
	}, nil
}

func (f *householdMatrixFake) GetUserSettings(context.Context, *leaflabapipb.GetUserSettingsRequest, ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error) {
	return &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"}, nil
}

func (f *householdMatrixFake) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func hmOwnNode() *leaflabapipb.RegionTreeNode {
	return &leaflabapipb.RegionTreeNode{
		RegionId: hmOwnRegionID, Name: hmOwnRegionName, SensorCount: 1, InclusiveSensorCount: 1,
	}
}

func hmSharedSubtree(access, owner string) *leaflabapipb.RegionTreeNode {
	bench := &leaflabapipb.RegionTreeNode{
		RegionId: hmBenchRegionID, Name: hmBenchRegion, AccessLevel: access,
		OwnerDisplayName: owner, SensorCount: 1, InclusiveSensorCount: 1,
	}
	return &leaflabapipb.RegionTreeNode{
		RegionId: hmSharedRegionID, Name: hmSharedRegion, AccessLevel: access,
		OwnerDisplayName: owner, SensorCount: 1, InclusiveSensorCount: 2,
		Children: []*leaflabapipb.RegionTreeNode{bench},
	}
}

// forest answers as GetRegionTree does for the caller: the caller's own
// locations, plus -- with includeShared and household access -- the shared
// location and the locations beneath it, marked view-only.
func (f *householdMatrixFake) forest(includeShared bool) []*leaflabapipb.RegionTreeNode {
	switch {
	case f.owned:
		return []*leaflabapipb.RegionTreeNode{
			hmSharedSubtree("", ""),
			{RegionId: hmNotSharedRegionID, Name: hmNotSharedRegion, SensorCount: 1, InclusiveSensorCount: 1},
		}
	case f.sharedLocationVisible():
		if includeShared {
			return []*leaflabapipb.RegionTreeNode{hmSharedSubtree("view", hmOwnerName), hmOwnNode()}
		}
		return []*leaflabapipb.RegionTreeNode{hmOwnNode()}
	default:
		return []*leaflabapipb.RegionTreeNode{hmOwnNode()}
	}
}

func findHMRegion(nodes []*leaflabapipb.RegionTreeNode, id int64) *leaflabapipb.RegionTreeNode {
	for _, n := range nodes {
		if n.GetRegionId() == id {
			return n
		}
		if found := findHMRegion(n.GetChildren(), id); found != nil {
			return found
		}
	}
	return nil
}

func (f *householdMatrixFake) GetRegionTree(_ context.Context, in *leaflabapipb.GetRegionTreeRequest, _ ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	if in.GetRootRegionId() == 0 {
		return &leaflabapipb.GetRegionTreeResponse{Regions: f.forest(in.GetIncludeShared())}, nil
	}
	// A drilled-into root is visible when the caller may see it at all: the
	// owner's own, or a location shared with their household.
	if node := findHMRegion(f.forest(true), in.GetRootRegionId()); node != nil {
		return &leaflabapipb.GetRegionTreeResponse{Regions: []*leaflabapipb.RegionTreeNode{node}}, nil
	}
	return nil, status.Error(codes.NotFound, "region not found")
}

func hmShareSince() *timestamppb.Timestamp {
	return timestamppb.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
}

func (f *householdMatrixFake) ListShares(context.Context, *leaflabapipb.ListSharesRequest, ...grpc.CallOption) (*leaflabapipb.ListSharesResponse, error) {
	resp := &leaflabapipb.ListSharesResponse{}
	switch {
	case f.owned && f.hasHousehold:
		if f.boardSharedToHousehold {
			resp.SharedByMe = append(resp.SharedByMe, &leaflabapipb.SharedByMeShare{
				ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
				TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_BOARD,
				TargetId:   hmBoardID, TargetName: hmBoardName, BoardId: hmBoardID, BoardName: hmBoardName,
				SharedWithDisplayName: "your household", HouseholdShareId: hmBoardHouseholdShareID,
				Access: leaflabapipb.SharedAccess_SHARED_ACCESS_HELP_RUN, Since: hmShareSince(),
			})
		}
		if f.locationSharedToHousehold {
			resp.SharedByMe = append(resp.SharedByMe, &leaflabapipb.SharedByMeShare{
				ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
				TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION,
				TargetId:   hmSharedRegionID, TargetName: hmSharedRegion,
				SharedWithDisplayName: "your household", HouseholdShareId: hmLocationHouseholdShareID,
				Access: leaflabapipb.SharedAccess_SHARED_ACCESS_VIEW, Since: hmShareSince(),
			})
		}
	case f.locationOnly && f.accessOpen.Load():
		resp.SharedWithMe = append(resp.SharedWithMe, &leaflabapipb.SharedWithMeShare{
			ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
			TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION,
			TargetId:   hmSharedRegionID, TargetName: hmSharedRegion, OwnerDisplayName: hmOwnerName,
			HouseholdShareId: hmLocationHouseholdShareID,
			Access:           leaflabapipb.SharedAccess_SHARED_ACCESS_VIEW, Since: hmShareSince(),
		})
	case f.access == "change" && f.accessOpen.Load():
		resp.SharedWithMe = append(resp.SharedWithMe,
			&leaflabapipb.SharedWithMeShare{
				ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
				TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_BOARD,
				TargetId:   hmBoardID, TargetName: hmBoardName, BoardId: hmBoardID, BoardName: hmBoardName,
				OwnerDisplayName: hmOwnerName, HouseholdShareId: hmBoardHouseholdShareID,
				Access: leaflabapipb.SharedAccess_SHARED_ACCESS_HELP_RUN, Since: hmShareSince(),
			},
			&leaflabapipb.SharedWithMeShare{
				ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
				TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION,
				TargetId:   hmSharedRegionID, TargetName: hmSharedRegion, OwnerDisplayName: hmOwnerName,
				HouseholdShareId: hmLocationHouseholdShareID,
				Access:           leaflabapipb.SharedAccess_SHARED_ACCESS_VIEW, Since: hmShareSince(),
			},
		)
	case f.access == "view" && f.accessOpen.Load() && !f.locationOnly:
		resp.SharedWithMe = append(resp.SharedWithMe, &leaflabapipb.SharedWithMeShare{
			BoardShareId: 9, BoardId: hmBoardID, BoardName: hmBoardName,
			OwnerDisplayName: hmOwnerName, ViewOnly: true, Since: hmShareSince(),
		})
	}
	return resp, nil
}

func (f *householdMatrixFake) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	if !f.hasHousehold || !f.accessOpen.Load() {
		return &leaflabapipb.GetHouseholdResponse{}, nil
	}
	return &leaflabapipb.GetHouseholdResponse{
		HasHousehold:       true,
		HouseholdId:        5,
		ManagerDisplayName: hmOwnerName,
		CallerIsManager:    f.callerManager,
		Members: []*leaflabapipb.HouseholdMember{
			{LeaflabUserId: 1, DisplayName: hmOwnerName, IsManager: true, Since: hmShareSince()},
			{LeaflabUserId: 2, DisplayName: hmMemberName, IsManager: false, Since: hmShareSince()},
		},
	}, nil
}

// CheckBrowserFlashBoard refuses a household member flashing the owner's
// board the way leaflab-api does, writing nothing.
func (f *householdMatrixFake) CheckBrowserFlashBoard(_ context.Context, in *leaflabapipb.CheckBrowserFlashBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.CheckBrowserFlashBoardResponse, error) {
	if !f.owned {
		return nil, status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+"flash the board")
	}
	return &leaflabapipb.CheckBrowserFlashBoardResponse{Known: true}, nil
}

func (f *householdMatrixFake) RenameBoard(_ context.Context, _ *leaflabapipb.RenameBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.RenameBoardResponse, error) {
	f.recordWrite("RenameBoard")
	if !f.owned && f.access != "change" {
		return nil, status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+"rename the board")
	}
	return &leaflabapipb.RenameBoardResponse{}, nil
}

func (f *householdMatrixFake) ReleaseBoard(context.Context, *leaflabapipb.ReleaseBoardRequest, ...grpc.CallOption) (*leaflabapipb.ReleaseBoardResponse, error) {
	return nil, f.ownerOnly("ReleaseBoard")
}

func (f *householdMatrixFake) CreateRepairCode(context.Context, *leaflabapipb.CreateRepairCodeRequest, ...grpc.CallOption) (*leaflabapipb.CreateRepairCodeResponse, error) {
	return nil, f.ownerOnly("CreateRepairCode")
}

func (f *householdMatrixFake) ApproveRelease(context.Context, *leaflabapipb.ApproveReleaseRequest, ...grpc.CallOption) (*leaflabapipb.ApproveReleaseResponse, error) {
	return nil, f.ownerOnly("ApproveRelease")
}

func (f *householdMatrixFake) ShareBoard(context.Context, *leaflabapipb.ShareBoardRequest, ...grpc.CallOption) (*leaflabapipb.ShareBoardResponse, error) {
	return nil, f.ownerOnly("ShareBoard")
}

func (f *householdMatrixFake) ShareWithHousehold(context.Context, *leaflabapipb.ShareWithHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.ShareWithHouseholdResponse, error) {
	return nil, f.ownerOnly("ShareWithHousehold")
}

func (f *householdMatrixFake) EndHouseholdShare(context.Context, *leaflabapipb.EndHouseholdShareRequest, ...grpc.CallOption) (*leaflabapipb.EndHouseholdShareResponse, error) {
	return nil, f.ownerOnly("EndHouseholdShare")
}

func (f *householdMatrixFake) CreateRegion(context.Context, *leaflabapipb.CreateRegionRequest, ...grpc.CallOption) (*leaflabapipb.CreateRegionResponse, error) {
	return nil, f.ownerOnly("CreateRegion")
}

func (f *householdMatrixFake) RenameRegion(context.Context, *leaflabapipb.RenameRegionRequest, ...grpc.CallOption) (*leaflabapipb.RenameRegionResponse, error) {
	return nil, f.ownerOnly("RenameRegion")
}

func (f *householdMatrixFake) ReparentRegion(context.Context, *leaflabapipb.ReparentRegionRequest, ...grpc.CallOption) (*leaflabapipb.ReparentRegionResponse, error) {
	return nil, f.ownerOnly("ReparentRegion")
}

func (f *householdMatrixFake) PlaceSensor(_ context.Context, _ *leaflabapipb.PlaceSensorRequest, _ ...grpc.CallOption) (*leaflabapipb.PlaceSensorResponse, error) {
	f.recordWrite("PlaceSensor")
	if !f.owned && f.access != "change" {
		return nil, status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+"place the sensor")
	}
	return &leaflabapipb.PlaceSensorResponse{}, nil
}

func (f *householdMatrixFake) SetBoardRegion(_ context.Context, in *leaflabapipb.SetBoardRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.SetBoardRegionResponse, error) {
	f.recordWrite("SetBoardRegion")
	if !f.owned && f.access != "change" {
		return nil, status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+"move the board")
	}
	return &leaflabapipb.SetBoardRegionResponse{BoardId: in.GetBoardId()}, nil
}

func (f *householdMatrixFake) RetireSensor(context.Context, *leaflabapipb.RetireSensorRequest, ...grpc.CallOption) (*leaflabapipb.RetireSensorResponse, error) {
	f.recordWrite("RetireSensor")
	if !f.owned && f.access != "change" {
		return nil, status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+"retire the sensor")
	}
	return &leaflabapipb.RetireSensorResponse{}, nil
}

func (f *householdMatrixFake) RenameSensor(_ context.Context, in *leaflabapipb.RenameSensorRequest, _ ...grpc.CallOption) (*leaflabapipb.RenameSensorResponse, error) {
	f.recordWrite("RenameSensor")
	if !f.owned && f.access != "change" {
		return nil, status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+"rename the sensor")
	}
	return &leaflabapipb.RenameSensorResponse{}, nil
}

func (f *householdMatrixFake) AddSensorChip(context.Context, *leaflabapipb.AddSensorChipRequest, ...grpc.CallOption) (*leaflabapipb.AddSensorChipResponse, error) {
	f.recordWrite("AddSensorChip")
	if !f.owned && f.access != "change" {
		return nil, status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+"add a sensor")
	}
	return &leaflabapipb.AddSensorChipResponse{}, nil
}

func (f *householdMatrixFake) RewireChip(context.Context, *leaflabapipb.RewireChipRequest, ...grpc.CallOption) (*leaflabapipb.RewireChipResponse, error) {
	f.recordWrite("RewireChip")
	if !f.owned && f.access != "change" {
		return nil, status.Error(codes.PermissionDenied, hmOwnerOnlyRefusalPrefix+"rewire a sensor")
	}
	return &leaflabapipb.RewireChipResponse{}, nil
}

// --- request helpers ----------------------------------------------------------

func hmGet(t *testing.T, app *App, handler func(http.ResponseWriter, *http.Request), req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func hmPathRequest(method, path, param, value string, form url.Values, htmx bool) *http.Request {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	if param != "" {
		req.SetPathValue(param, value)
	}
	return req
}

func hmRegionDetailRequest(regionID string) *http.Request {
	return hmPathRequest(http.MethodGet, "/regions/"+regionID, "region_id", regionID, nil, false)
}

func hmSensorHistoryRequest(sensorID string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/sensors/"+sensorID+"/history?sensor_name=canopy-temp&board_id=7", nil)
	req.SetPathValue("sensor_id", sensorID)
	return req
}

func hmTimelineRequest(boardID string) *http.Request {
	return hmPathRequest(http.MethodGet, "/boards/"+boardID+"/timeline", "board_id", boardID, nil, false)
}

func hmContains(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func hmAbsent(t *testing.T, body string, bads ...string) {
	t.Helper()
	for _, bad := range bads {
		if strings.Contains(body, bad) {
			t.Errorf("page must not contain %q", bad)
		}
	}
}

// --- owner: share paths and confirmation wording -----------------------------

// TestHouseholdUI_OwnerBoardSharePanelConfirmation covers the owner's Share tab
// on a board: both the friend and the household path, the household
// confirmation's wording before confirming, the withdraw form once shared, and
// the household option hidden while the owner is in no household.
func TestHouseholdUI_OwnerBoardSharePanelConfirmation(t *testing.T) {
	t.Run("in household, not shared yet", func(t *testing.T) {
		app := hmApp(newHMOwnerFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "share"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body,
			`id="board-share-panel"`,
			`id="share-recipient-email"`, `action="/boards/7/share"`, "Share view-only",
			`id="board-household-share"`, "Share with your household",
			`action="/boards/7/share/household"`, "Share with household",
			hmBoardShareConfirm,
		)
		hmAbsent(t, body, "Withdraw from household", `action="/household-shares/61/withdraw"`)
	})

	t.Run("already shared", func(t *testing.T) {
		app := hmApp(newHMOwnerSharingFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "share"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body,
			"Garden Shed is shared with your household. Members can see it and help run it.",
			`action="/household-shares/61/withdraw"`,
			`name="board_id" value="7"`,
			"Withdraw from household",
			"Withdraw Garden Shed from your household? They lose access immediately.",
		)
		hmAbsent(t, body, `action="/boards/7/share/household"`)
	})

	t.Run("no household hides the household option", func(t *testing.T) {
		app := hmApp(newHMOwnerNoHouseholdFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "share"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		// The friend share path stays; the household path is gone.
		hmContains(t, body, `id="board-share-panel"`, `id="share-recipient-email"`)
		hmAbsent(t, body,
			`id="board-household-share"`, "Share with your household",
			`action="/boards/7/share/household"`, "Share with household", hmBoardShareConfirm,
		)
	})
}

// TestHouseholdUI_OwnerLocationSharePanelConfirmation covers the owner's Share
// panel on one location: hidden while in no household, the view-only
// confirmation wording before sharing, and the withdraw form once shared.
func TestHouseholdUI_OwnerLocationSharePanelConfirmation(t *testing.T) {
	t.Run("in household, not shared yet", func(t *testing.T) {
		app := hmApp(newHMOwnerFake())
		rec := hmGet(t, app, app.handleRegionDetail, hmRegionDetailRequest("42"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body,
			`id="location-share-panel"`,
			"Share this location with your household",
			"Sharing a location is view-only and shows only the readings taken there.",
			`action="/regions/42/share/household"`,
			"Share location with household",
			hmLocationShareConfirm,
		)
		hmAbsent(t, body, "Withdraw from household")
	})

	t.Run("already shared", func(t *testing.T) {
		app := hmApp(newHMOwnerSharingFake())
		rec := hmGet(t, app, app.handleRegionDetail, hmRegionDetailRequest("42"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body,
			`action="/household-shares/62/withdraw"`,
			`name="region_id" value="42"`,
			"Withdraw from household",
			"Withdraw Greenhouse from your household? Your household loses access immediately.",
		)
		hmAbsent(t, body, `action="/regions/42/share/household"`)
	})

	t.Run("no household hides the panel", func(t *testing.T) {
		app := hmApp(newHMOwnerNoHouseholdFake())
		rec := hmGet(t, app, app.handleRegionDetail, hmRegionDetailRequest("42"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmAbsent(t, body, `id="location-share-panel"`, "Share this location with", `action="/regions/42/share/household"`)
		// The owner's own rename and re-parent controls still show.
		hmContains(t, body, `action="/regions/42/rename"`, `action="/regions/42/reparent"`)
	})
}

// TestHouseholdUI_OwnerPlacementAudienceNamesMembers proves the owner is told
// who will see a sensor placed in (or beneath) a location shared with their
// household, and that the labels only appear when a location is shared.
func TestHouseholdUI_OwnerPlacementAudienceNamesMembers(t *testing.T) {
	t.Run("location shared with the household", func(t *testing.T) {
		app := hmApp(newHMOwnerSharingFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "edit"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body,
			"Recorded in ", hmSharedRegion,
			"Visible to ", hmMemberName,
			"A sensor placed in a location shared with your household is visible to ", hmMemberName,
			"Greenhouse (shared with your household)",
		)
		// The location beneath the shared one is shared too; the unshared
		// location is not marked and its sensor has no audience line.
		hmContains(t, body, "Greenhouse Bench (shared with your household)")
		hmContains(t, body, ">Attic<")
		hmAbsent(t, body, "Attic (shared with your household)")
	})

	t.Run("no location shared", func(t *testing.T) {
		app := hmApp(newHMOwnerFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "edit"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmAbsent(t, body,
			"Visible to ", "shared with your household",
			"A sensor placed in a location shared with your household",
		)
		hmContains(t, body, "Recorded in ", hmSharedRegion)
	})
}

// --- member: board views and help-run controls --------------------------------

// TestHouseholdUI_MemberBoardDetailOverview covers a household member's view of
// a shared board on the overview, build history and sensor-change tabs: the
// owner is named, the change log shows, no owner-only control or section
// appears, and "Placed somewhere not shared" is distinct from unplaced.
func TestHouseholdUI_MemberBoardDetailOverview(t *testing.T) {
	t.Run("overview", func(t *testing.T) {
		app := hmApp(newHMMemberFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardDetailRequest("7"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		// The board, its sensors, readings and location names for the shared
		// locations, all marked with the owner's name.
		hmContains(t, body,
			hmBoardName, "canopy-temp", "21.5 °C", "Average", "20.2 °C", "22.8 °C",
			"shared by "+hmOwnerName,
			hmSharedRegion, hmBenchRegion,
			"Placed somewhere not shared",
			`href="/boards/7/dashboard"`, `href="/boards/7/timeline"`, `/sensors/10/history?`,
		)
		// The change log shows to a member: who last changed it and recent
		// changes, including one made through an API key.
		hmContains(t, body,
			`id="board-change-log"`,
			"Last changed by", hmMemberName,
			"Recent changes", "Renamed the board to Garden Shed",
			"Added a sensor", "(through an API key)",
		)
		// The help-run tabs are there; the Share tab is not.
		hmContains(t, body, `href="/boards/7?tab=edit"`, `href="/boards/7?tab=history"`, `href="/boards/7?tab=sensor-history"`)
		hmAbsent(t, body, `href="/boards/7?tab=share"`)

		hmAbsent(t, body,
			"Release this board", "Re-pair this board", "/boards/7/release", "/boards/7/repair-code",
			`id="board-share-panel"`, "Share with household", "firmware/approve", hmOwnerEmail,
		)
	})

	t.Run("build history tab", func(t *testing.T) {
		app := hmApp(newHMMemberFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "history"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, `id="board-change-log"`, "Releases")
		// Approving stays with the owner: the member sees the notice without
		// the approve form.
		hmContains(t, body, "Approving a release belongs to the board's owner. If this board needs a reflash, do it sitting with the owner.")
		hmAbsent(t, body, "/boards/7/firmware/approve")
	})

	t.Run("sensor changes tab", func(t *testing.T) {
		app := hmApp(newHMMemberFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "sensor-history"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, "Sensor changes", "Wiring history", "canopy-temp")
		hmAbsent(t, body, "Release this board", "/boards/7/release", `id="board-share-panel"`)
	})

	t.Run("owner still gets the owner-only controls", func(t *testing.T) {
		app := hmApp(newHMOwnerSharingFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "edit"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body,
			`hx-post="/boards/7/rename"`,
			`action="/boards/7/release"`,
			`id="repair-code-panel"`,
			"/boards/7/repair-code",
			"Release this board", "Re-pair this board",
		)
		hmAbsent(t, body, "You help run ")
	})
}

// TestHouseholdUI_MemberEditTabHelpRunControls covers the member's edit view:
// the change controls the API allows them, the owner-only ones hidden, the
// help-run banner, the placement picker offering only the owner's locations
// shared with the household, and no control for a placement that is not
// shared.
func TestHouseholdUI_MemberEditTabHelpRunControls(t *testing.T) {
	app := hmApp(newHMMemberFake())
	rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "edit"))
	require.Equal(t, http.StatusOK, rec.Code)
	body := html.UnescapeString(rec.Body.String())

	// The banner says whose board it is and what stays with the owner.
	hmContains(t, body,
		"You help run Garden Shed, which belongs to Alice Owner. Releasing it, re-pair codes, flashing from the web and firmware approvals stay with the owner.",
	)

	// The change controls a member may use: sensor rename/retire/place, add
	// and rewire a chip.
	hmContains(t, body,
		`hx-post="/sensors/10/rename"`, `hx-post="/sensors/10/retire"`, `hx-post="/sensors/10/place"`,
		`id="add-chip"`, "Rewire a chip", `hx-post="/sensors/10/rewire"`, `id="rewire-chip-10"`,
	)
	// The placement picker offers only the owner's locations shared with the
	// household.
	hmContains(t, body, `<option value="42"`, hmSharedRegion, `<option value="44"`)
	hmAbsent(t, body, ">Attic<", `value="43"`)

	// The board is placed somewhere not shared: named as such, distinct from
	// unplaced, and with no control to change it. Its sensor likewise.
	hmContains(t, body, "Placed somewhere not shared")
	hmAbsent(t, body, `hx-post="/boards/7/region"`, `hx-post="/sensors/11/place"`)
	hmContains(t, body, `hx-post="/sensors/12/place"`)

	// Every owner-only control is hidden.
	hmAbsent(t, body,
		`action="/boards/7/release"`, "Release this board",
		`id="repair-code-panel"`, "Re-pair this board", `/boards/7/repair-code`,
		`/boards/7/share`, "Share with household", `id="board-share-panel"`,
		"firmware/approve",
	)
}

// TestHouseholdUI_MemberBoardRenameControlOnEditTab proves a household member
// helping run a shared board is offered the board rename control on the edit
// view (FR 877beeab: a member can rename it). The rename route itself already
// answers a member (see TestHouseholdUI_MemberRenameBoardPathAcceptsMemberChange).
func TestHouseholdUI_MemberBoardRenameControlOnEditTab(t *testing.T) {
	app := hmApp(newHMMemberFake())
	rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "edit"))
	require.Equal(t, http.StatusOK, rec.Code)
	body := html.UnescapeString(rec.Body.String())

	hmContains(t, body, `id="board-header"`, `hx-post="/boards/7/rename"`, "Rename")
}

// TestHouseholdUI_MemberDashboardsHistoryAndTimelineNameOwner covers the pages
// that chart or list a member's shared board's readings: each series and row
// carries the owner's name.
func TestHouseholdUI_MemberDashboardsHistoryAndTimelineNameOwner(t *testing.T) {
	t.Run("board dashboard", func(t *testing.T) {
		app := hmApp(newHMMemberFake())
		rec := hmGet(t, app, app.handleBoardDashboard, newBoardDashboardReq("/boards/7/dashboard?sensors=all", "7"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, "canopy-temp", "shared by "+hmOwnerName)
		// The silent sensor in an unshared location shows as placed somewhere
		// not shared, never its location.
		hmContains(t, body, "soil-temp", "Placed somewhere not shared")
		hmAbsent(t, body, hmNotSharedRegion, hmOwnerEmail)
	})

	t.Run("location dashboard", func(t *testing.T) {
		app := hmApp(newHMMemberFake())
		rec := hmGet(t, app, app.handleLocationDashboard, newLocationDashboardRequest("42", ""))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, "canopy-temp", "shared by "+hmOwnerName)
		hmAbsent(t, body, hmNotSharedRegion, hmOwnerEmail)
	})

	t.Run("sensor history", func(t *testing.T) {
		app := hmApp(newHMMemberFake())
		rec := hmGet(t, app, app.handleSensorHistory, hmSensorHistoryRequest("10"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, "canopy-temp · shared by "+hmOwnerName)
		hmAbsent(t, body, hmOwnerEmail)
	})

	t.Run("sensor timeline", func(t *testing.T) {
		app := hmApp(newHMMemberFake())
		rec := hmGet(t, app, app.handleSensorTimeline, hmTimelineRequest("7"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, "canopy-temp", "Shared by "+hmOwnerName+".")
		// A member helping run the board still sees its location.
		hmContains(t, body, hmSharedRegion)
		hmAbsent(t, body, hmOwnerEmail)
	})
}

// TestHouseholdUI_MemberRenameBoardPathAcceptsMemberChange proves the rename
// route itself answers a household member with the rename control, so the
// missing control is purely the page's.
func TestHouseholdUI_MemberRenameBoardPathAcceptsMemberChange(t *testing.T) {
	fake := newHMMemberFake()
	app := hmApp(fake)
	form := url.Values{"name": {"Garden Shed"}}
	req := hmPathRequest(http.MethodPost, "/boards/7/rename", "board_id", "7", form, true)

	rec := hmGet(t, app, app.handleRenameBoard, req)
	require.Equal(t, http.StatusOK, rec.Code)
	body := html.UnescapeString(rec.Body.String())
	hmContains(t, body, `id="board-header"`, `hx-post="/boards/7/rename"`, hmBoardName)
	assert.Equal(t, []string{"RenameBoard"}, fake.writeAttempts())
}

// TestHouseholdUI_MemberOwnerOnlyPostsShowOwnerMessage proves a member's direct
// POST of an owner-only action is refused by the API and the UI shows the
// "belongs to the owner" message verbatim, with nothing changed.
func TestHouseholdUI_MemberOwnerOnlyPostsShowOwnerMessage(t *testing.T) {
	t.Run("release board", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		form := url.Values{"confirm": {"1"}}
		req := hmPathRequest(http.MethodPost, "/boards/7/release", "board_id", "7", form, false)

		rec := hmGet(t, app, app.handleReleaseBoard, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"ReleaseBoard", loc.Query().Get("release_error"))
		assert.Equal(t, []string{"ReleaseBoard"}, fake.writeAttempts())
	})

	t.Run("re-pair code", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		req := hmPathRequest(http.MethodPost, "/boards/7/repair-code", "board_id", "7", nil, true)

		rec := hmGet(t, app, app.handleCreateRepairCode, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())
		hmContains(t, body, hmOwnerOnlyRefusalPrefix+"CreateRepairCode")
		hmAbsent(t, body, `id="repair-code-value"`)
		assert.Equal(t, []string{"CreateRepairCode"}, fake.writeAttempts())
	})

	t.Run("approve release", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		form := url.Values{"release_id": {"3"}, "tab": {"history"}}
		req := hmPathRequest(http.MethodPost, "/boards/7/firmware/approve", "board_id", "7", form, false)

		rec := hmGet(t, app, app.handleApproveRelease, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"ApproveRelease", loc.Query().Get("firmware_error"))
		assert.Equal(t, []string{"ApproveRelease"}, fake.writeAttempts())
	})

	t.Run("share board view-only", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		form := url.Values{"recipient_email": {"friend@example.test"}}
		req := hmPathRequest(http.MethodPost, "/boards/7/share", "board_id", "7", form, false)

		rec := hmGet(t, app, app.handleShareBoard, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"ShareBoard", loc.Query().Get("share_error"))
		assert.Equal(t, []string{"ShareBoard"}, fake.writeAttempts())
	})

	t.Run("share board with household", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		req := hmPathRequest(http.MethodPost, "/boards/7/share/household", "board_id", "7", nil, false)

		rec := hmGet(t, app, app.handleShareBoardWithHousehold, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"ShareWithHousehold", loc.Query().Get("household_share_error"))
		assert.Equal(t, []string{"ShareWithHousehold"}, fake.writeAttempts())
	})

	t.Run("share location with household", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		req := hmPathRequest(http.MethodPost, "/regions/42/share/household", "region_id", "42", nil, false)

		rec := hmGet(t, app, app.handleShareRegionWithHousehold, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"ShareWithHousehold", loc.Query().Get("household_share_error"))
		assert.Equal(t, []string{"ShareWithHousehold"}, fake.writeAttempts())
	})

	t.Run("withdraw household share", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		req := hmPathRequest(http.MethodPost, "/household-shares/62/withdraw", "share_id", "62", url.Values{}, false)

		rec := hmGet(t, app, app.handleWithdrawHouseholdShare, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"EndHouseholdShare", loc.Query().Get("error"))
		assert.Equal(t, []string{"EndHouseholdShare"}, fake.writeAttempts())
	})

	t.Run("create location", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		form := url.Values{"name": {"Shed"}}
		req := hmPathRequest(http.MethodPost, "/regions/create", "", "", form, false)

		rec := hmGet(t, app, app.handleCreateRegion, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"CreateRegion", loc.Query().Get("error"))
		assert.Equal(t, []string{"CreateRegion"}, fake.writeAttempts())
	})

	t.Run("rename owner's location", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		form := url.Values{"name": {"Hijacked"}, "next": {"/regions/42"}}
		req := hmPathRequest(http.MethodPost, "/regions/42/rename", "region_id", "42", form, false)

		rec := hmGet(t, app, app.handleRenameRegion, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"RenameRegion", loc.Query().Get("error"))
		assert.Equal(t, []string{"RenameRegion"}, fake.writeAttempts())
	})

	t.Run("move owner's location", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		form := url.Values{"parent_region_id": {"43"}, "next": {"/regions/42"}}
		req := hmPathRequest(http.MethodPost, "/regions/42/reparent", "region_id", "42", form, false)

		rec := hmGet(t, app, app.handleReparentRegion, req)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, hmOwnerOnlyRefusalPrefix+"ReparentRegion", loc.Query().Get("error"))
		assert.Equal(t, []string{"ReparentRegion"}, fake.writeAttempts())
	})

	t.Run("web flash writes nothing", func(t *testing.T) {
		fake := newHMMemberFake()
		app := hmApp(fake)
		req := httptest.NewRequest(http.MethodGet, "/flash/board?device_id="+hmDeviceID, nil)

		rec := hmGet(t, app, app.handleBrowserFlashBoard, req)
		require.Equal(t, http.StatusForbidden, rec.Code)
		// The page's JSON call surfaces the API's owner message and the board
		// is never written to.
		assert.Contains(t, rec.Body.String(), hmOwnerOnlyRefusalPrefix+"flash the board")
		assert.Empty(t, fake.writeAttempts())
	})
}

// TestHouseholdUI_MemberSharingPageListsHouseholdShares covers the member's
// /sharing page: the household lists show what is shared with them, naming the
// owner, and offer no withdraw control for what they received.
func TestHouseholdUI_MemberSharingPageListsHouseholdShares(t *testing.T) {
	app := hmApp(newHMMemberFake())
	rec := hmGet(t, app, app.handleSharing, httptest.NewRequest(http.MethodGet, "/sharing", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := html.UnescapeString(rec.Body.String())

	hmContains(t, body,
		`id="household-shared-with-me"`, "Shared with my household",
		`href="/boards/7"`, `href="/regions/42"`,
		hmBoardName, hmSharedRegion, hmOwnerName, "Can help run", "View only", "2026-12-01",
		`id="household-shared-by-me"`, "You have not shared any boards or locations with your household.",
	)
	hmAbsent(t, body, `action="/household-shares/61/withdraw"`, `action="/household-shares/62/withdraw"`)
}

// --- location-only viewer ----------------------------------------------------

// TestHouseholdUI_LocationViewerSeesSharedLocationViewOnly covers a viewer who
// only has a location shared with their household: the location and its
// subtree show view-only with the owner's name and no change controls, an
// unshared location is nonexistent, and the readings chart with the owner.
func TestHouseholdUI_LocationViewerSeesSharedLocationViewOnly(t *testing.T) {
	t.Run("locations list", func(t *testing.T) {
		app := hmApp(newHMLocationViewerFake())
		rec := hmGet(t, app, app.handleRegions, httptest.NewRequest(http.MethodGet, "/regions", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body,
			`href="/regions/42"`, hmSharedRegion, "View only", "shared by "+hmOwnerName,
			`href="/regions/44"`, hmBenchRegion,
			`href="/regions/88"`, hmOwnRegionName,
			`action="/regions/88/rename"`,
		)
		// No rename or re-parent control for the shared location, and the
		// create/re-parent pickers offer only the caller's own locations.
		hmAbsent(t, body, `action="/regions/42/rename"`, `action="/regions/42/reparent"`, `value="42"`, hmOwnerEmail)
	})

	t.Run("shared location page", func(t *testing.T) {
		app := hmApp(newHMLocationViewerFake())
		rec := hmGet(t, app, app.handleRegionDetail, hmRegionDetailRequest("42"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, hmSharedRegion, "View only", "shared by "+hmOwnerName, "temperature (°C)")
		hmAbsent(t, body,
			`action="/regions/42/rename"`, `action="/regions/42/reparent"`,
			`id="location-share-panel"`, `action="/regions/42/share/household"`,
			hmOwnerEmail,
		)
	})

	t.Run("unshared location is nonexistent", func(t *testing.T) {
		app := hmApp(newHMLocationViewerFake())
		rec := hmGet(t, app, app.handleRegionDetail, hmRegionDetailRequest("43"))
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.NotContains(t, rec.Body.String(), hmNotSharedRegion)
	})

	t.Run("shared location dashboard", func(t *testing.T) {
		app := hmApp(newHMLocationViewerFake())
		rec := hmGet(t, app, app.handleLocationDashboard, newLocationDashboardRequest("42", ""))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, "canopy-temp", "shared by "+hmOwnerName)
		hmAbsent(t, body, hmOwnerEmail)
	})

	t.Run("shared sensor history", func(t *testing.T) {
		app := hmApp(newHMLocationViewerFake())
		rec := hmGet(t, app, app.handleSensorHistory, hmSensorHistoryRequest("10"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, "canopy-temp · shared by "+hmOwnerName)
		hmAbsent(t, body, hmOwnerEmail)
	})

	t.Run("board page is nonexistent", func(t *testing.T) {
		app := hmApp(newHMLocationViewerFake())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardDetailRequest("7"))
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
}

// TestHouseholdUI_FriendKeepsViewOnlyBoard covers the existing friend path on
// the same fake: a friend's board stays view-only and the household lists stay
// empty.
func TestHouseholdUI_FriendKeepsViewOnlyBoard(t *testing.T) {
	app := hmApp(newHMFriendFake())
	rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "edit"))
	require.Equal(t, http.StatusOK, rec.Code)
	body := html.UnescapeString(rec.Body.String())

	hmContains(t, body, hmBoardName, "canopy-temp", "shared by "+hmOwnerName)
	hmAbsent(t, body,
		`/boards/7/rename`, `/boards/7/release`, `/sensors/10/place`,
		`tab=edit`, `tab=share`, hmSharedRegion, hmNotSharedRegion, hmOwnerEmail,
	)
}

// --- former member -----------------------------------------------------------

// TestHouseholdUI_FormerMemberSeesNothing covers a member whose household
// access has ended: every shared board or location page is nonexistent, lists
// drop the owner's items and names, and nothing is offered to rejoin.
func TestHouseholdUI_FormerMemberSeesNothing(t *testing.T) {
	t.Run("board pages are nonexistent", func(t *testing.T) {
		app := hmApp(newHMFormerMemberFake())
		for _, handler := range []struct {
			name string
			fn   func(http.ResponseWriter, *http.Request)
			req  *http.Request
		}{
			{"board detail", app.handleBoardDetail, newBoardDetailRequest("7")},
			{"sensor timeline", app.handleSensorTimeline, hmTimelineRequest("7")},
			{"board dashboard", app.handleBoardDashboard, newBoardDashboardReq("/boards/7/dashboard", "7")},
			{"sensor history", app.handleSensorHistory, hmSensorHistoryRequest("10")},
			{"location detail", app.handleRegionDetail, hmRegionDetailRequest("42")},
			{"location dashboard", app.handleLocationDashboard, newLocationDashboardRequest("42", "")},
		} {
			t.Run(handler.name, func(t *testing.T) {
				rec := hmGet(t, app, handler.fn, handler.req)
				assert.Equal(t, http.StatusNotFound, rec.Code)
				body := rec.Body.String()
				assert.NotContains(t, body, hmBoardName)
				assert.NotContains(t, body, hmSharedRegion)
				assert.NotContains(t, body, "canopy-temp")
			})
		}
	})

	t.Run("boards list drops the shared board", func(t *testing.T) {
		app := hmApp(newHMFormerMemberFake())
		rec := hmGet(t, app, app.handleBoards, httptest.NewRequest(http.MethodGet, "/boards", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, hmOwnBoardName)
		hmAbsent(t, body, hmBoardName, hmOwnerName, "shared by")
	})

	t.Run("locations list drops the shared location", func(t *testing.T) {
		app := hmApp(newHMFormerMemberFake())
		rec := hmGet(t, app, app.handleRegions, httptest.NewRequest(http.MethodGet, "/regions", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, hmOwnRegionName)
		hmAbsent(t, body, hmSharedRegion, hmBenchRegion, hmOwnerName, "View only")
	})

	t.Run("sharing page is empty", func(t *testing.T) {
		app := hmApp(newHMFormerMemberFake())
		rec := hmGet(t, app, app.handleSharing, httptest.NewRequest(http.MethodGet, "/sharing", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())

		hmContains(t, body, "Nothing is shared with your household yet.")
		hmAbsent(t, body, hmBoardName, hmSharedRegion, hmOwnerName, `href="/boards/7"`, `href="/regions/42"`)
	})
}

// TestHouseholdUI_MemberLiveStreamCoversWithdrawal opens the member's edit
// stream, proves it pushes the edit status, then ends the access: the next
// update sends no board content, the stream closes and the page is
// nonexistent.
func TestHouseholdUI_MemberLiveStreamCoversWithdrawal(t *testing.T) {
	fake := newHMMemberFake()
	transport := boardEventsFake{handler: make(chan rmq.MessageHandler, 1)}
	hub := htmxsse.NewHub(func(context.Context) (htmxsse.Transport, error) { return transport, nil }, htmxsse.DefaultConfig())
	srv := newLiveServer(t, fake, hub)

	frames := openStream(t, srv.URL+"/boards/7/events?tab=edit")
	first := nextFrame(t, frames, 2*time.Second)
	for _, want := range []string{"Reported sensors", "canopy-temp", "Reporting"} {
		assert.Contains(t, first, want)
	}
	for _, bad := range []string{"Release this board", "Re-pair this board", `id="board-share-panel"`, hmOwnerEmail} {
		assert.NotContains(t, first, bad)
	}

	deliver := <-transport.handler
	require.NoError(t, deliver(context.Background(), rmq.Message{RoutingKey: sensorchange.BoardEventTopic(hmBoardID)}))
	pushed := nextFrame(t, frames, 2*time.Second)
	assert.Contains(t, pushed, "canopy-temp")
	assert.NotContains(t, pushed, "Release this board")

	// Access ends: the next update sends no more board content and the
	// stream closes.
	fake.accessOpen.Store(false)
	require.NoError(t, deliver(context.Background(), rmq.Message{RoutingKey: sensorchange.BoardEventTopic(hmBoardID)}))
	for _, frame := range drainUntilStreamEnds(t, frames, 2*time.Second) {
		assert.NotContains(t, frame, "canopy-temp")
		assert.NotContains(t, frame, hmBoardName)
		assert.NotContains(t, frame, hmOwnerName)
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

// TestHouseholdUI_OwnerEmailNeverRenderedForMember proves the owner's email is
// never rendered to a household member even when the API leaks the owner
// contact, on every page that names the owner.
func TestHouseholdUI_OwnerEmailNeverRenderedForMember(t *testing.T) {
	leaky := func() *householdMatrixFake {
		f := newHMMemberFake()
		f.leakOwnerContact.Store(true)
		return f
	}

	t.Run("board page", func(t *testing.T) {
		app := hmApp(leaky())
		rec := hmGet(t, app, app.handleBoardDetail, newBoardTabRequest("7", "edit"))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())
		hmContains(t, body, hmOwnerName)
		hmAbsent(t, body, hmOwnerEmail)
	})

	t.Run("boards list", func(t *testing.T) {
		app := hmApp(leaky())
		rec := hmGet(t, app, app.handleBoards, httptest.NewRequest(http.MethodGet, "/boards", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())
		hmContains(t, body, "shared by "+hmOwnerName)
		hmAbsent(t, body, hmOwnerEmail)
	})

	t.Run("sharing page", func(t *testing.T) {
		app := hmApp(leaky())
		rec := hmGet(t, app, app.handleSharing, httptest.NewRequest(http.MethodGet, "/sharing", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		body := html.UnescapeString(rec.Body.String())
		hmContains(t, body, hmOwnerName)
		hmAbsent(t, body, hmOwnerEmail)
	})
}
