package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

type fakeLeafLabClient struct {
	LeafLabMCPClient

	regionResp   *leaflabapipb.GetRegionTreeResponse
	regionErr    error
	lastRegion   *leaflabapipb.GetRegionTreeRequest
	sensorsResp  *leaflabapipb.ListSensorsResponse
	sensorsErr   error
	lastSensors  *leaflabapipb.ListSensorsRequest
	queryResp    *leaflabapipb.QueryReadingsResponse
	queryErr     error
	lastQuery    *leaflabapipb.QueryReadingsRequest
	queryCalls   int
	settingsResp *leaflabapipb.GetUserSettingsResponse
	settingsErr  error
}

func (f *fakeLeafLabClient) GetRegionTree(_ context.Context, in *leaflabapipb.GetRegionTreeRequest, _ ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	f.lastRegion = in
	return f.regionResp, f.regionErr
}

func (f *fakeLeafLabClient) ListSensors(_ context.Context, in *leaflabapipb.ListSensorsRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error) {
	f.lastSensors = in
	return f.sensorsResp, f.sensorsErr
}

func (f *fakeLeafLabClient) QueryReadings(_ context.Context, in *leaflabapipb.QueryReadingsRequest, _ ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	f.queryCalls++
	f.lastQuery = in
	return f.queryResp, f.queryErr
}

func (f *fakeLeafLabClient) GetUserSettings(_ context.Context, _ *leaflabapipb.GetUserSettingsRequest, _ ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error) {
	return f.settingsResp, f.settingsErr
}

func TestResolvePeriodZone(t *testing.T) {
	ctx := context.Background()

	t.Run("explicit zone wins over saved setting", func(t *testing.T) {
		client := &fakeLeafLabClient{
			settingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "Europe/Berlin"},
		}
		zone, loc, err := ResolvePeriodZone(ctx, "America/Chicago", client)
		require.NoError(t, err)
		assert.Equal(t, "America/Chicago", zone)
		assert.Equal(t, "America/Chicago", loc.String())
	})

	t.Run("invalid explicit zone returns error", func(t *testing.T) {
		_, _, err := ResolvePeriodZone(ctx, "Not/A_Zone", &fakeLeafLabClient{})
		require.Error(t, err)
	})

	t.Run("falls back to saved user zone", func(t *testing.T) {
		client := &fakeLeafLabClient{
			settingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"},
		}
		zone, loc, err := ResolvePeriodZone(ctx, "", client)
		require.NoError(t, err)
		assert.Equal(t, "America/New_York", zone)
		assert.Equal(t, "America/New_York", loc.String())
	})

	t.Run("falls back to UTC when user setting empty or errors", func(t *testing.T) {
		zone, loc, err := ResolvePeriodZone(ctx, "", &fakeLeafLabClient{settingsErr: errors.New("boom")})
		require.NoError(t, err)
		assert.Equal(t, "UTC", zone)
		assert.Equal(t, time.UTC, loc)

		zone, loc, err = ResolvePeriodZone(ctx, "", nil)
		require.NoError(t, err)
		assert.Equal(t, "UTC", zone)
		assert.Equal(t, time.UTC, loc)
	})
}

func TestHandleFindLocations(t *testing.T) {
	client := &fakeLeafLabClient{
		regionResp: &leaflabapipb.GetRegionTreeResponse{
			Regions: []*leaflabapipb.RegionTreeNode{
				{
					RegionId:             1,
					Name:                 "Home",
					FullPath:             "Home",
					OwnerDisplayName:     "Alice",
					SensorCount:          1,
					InclusiveSensorCount: 3,
					Children: []*leaflabapipb.RegionTreeNode{
						{
							RegionId:             2,
							Name:                 "Greenhouse",
							FullPath:             "Home/Greenhouse",
							OwnerDisplayName:     "Bob",
							SensorCount:          2,
							InclusiveSensorCount: 2,
						},
					},
				},
			},
		},
	}

	out, err := handleFindLocations(context.Background(), client, FindLocationsInput{NameQuery: "home"})
	require.NoError(t, err)
	assert.Equal(t, "home", client.lastRegion.GetNameQuery())
	require.Len(t, out.Locations, 2)
	assert.Equal(t, LocationItem{
		ID:                   1,
		Name:                 "Home",
		FullPath:             "Home",
		OwnerDisplayName:     "Alice",
		SensorCount:          1,
		InclusiveSensorCount: 3,
	}, out.Locations[0])
	assert.Equal(t, LocationItem{
		ID:                   2,
		Name:                 "Greenhouse",
		FullPath:             "Home/Greenhouse",
		OwnerDisplayName:     "Bob",
		SensorCount:          2,
		InclusiveSensorCount: 2,
	}, out.Locations[1])
}

func TestHandleFindSensors(t *testing.T) {
	regionID := int64(2)
	sensorType := "temperature"
	client := &fakeLeafLabClient{
		sensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{
					SensorId:            10,
					SensorName:          "North Temp",
					BoardId:             5,
					BoardName:           "esp-1",
					SensorType:          "temperature",
					Unit:                "C",
					CurrentLocationPath: "Home/Greenhouse",
					RegionId:            &regionID,
					State:               leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
					LastHeard:           timestamppb.New(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)),
				},
				{SensorId: 11, State: leaflabapipb.SensorState_SENSOR_STATE_INACTIVE},
				{SensorId: 12, State: leaflabapipb.SensorState_SENSOR_STATE_RETIRED},
			},
		},
	}

	out, err := handleFindSensors(context.Background(), client, FindSensorsInput{
		RegionID:   &regionID,
		SensorType: &sensorType,
	})
	require.NoError(t, err)
	require.NotNil(t, client.lastSensors.RegionId)
	assert.Equal(t, int64(2), *client.lastSensors.RegionId)
	require.Len(t, out.Sensors, 3)
	for i, state := range []string{"active", "inactive", "retired"} {
		assert.Equal(t, int64(10+i), out.Sensors[i].SensorID)
		assert.Equal(t, state, out.Sensors[i].State)
	}
	assert.Equal(t, "2026-05-01T12:00:00Z", out.Sensors[0].LastHeardAt)
	assert.Empty(t, out.Sensors[1].LastHeardAt)
	assert.Equal(t, "Home/Greenhouse", out.Sensors[0].CurrentLocationPath)
	assert.Equal(t, "C", out.Sensors[0].Unit)
}

func TestHandleReadingSummary(t *testing.T) {
	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	minTime := from.Add(2 * time.Hour)
	maxTime := from.Add(14 * time.Hour)

	client := &fakeLeafLabClient{
		settingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/Chicago"},
		queryResp: &leaflabapipb.QueryReadingsResponse{
			From:                 timestamppb.New(from),
			To:                   timestamppb.New(to),
			TimeZone:             "America/Chicago",
			ExcludedInvalidCount: 3,
			PlacementInferred:    true,
			Series: []*leaflabapipb.ReadingSeries{
				{
					Label:                "Greenhouse temp",
					SensorType:           "temperature",
					Unit:                 "C",
					ExcludedInvalidCount: 3,
					Points: []*leaflabapipb.SeriesPoint{
						{
							Average:        21.5,
							Min:            16.2,
							Max:            27.8,
							Count:          48,
							MinTime:        timestamppb.New(minTime),
							MinSensorId:    10,
							MinSensorLabel: "North Temp",
							MaxTime:        timestamppb.New(maxTime),
							MaxSensorId:    11,
							MaxSensorLabel: "South Temp",
						},
					},
				},
			},
		},
	}

	out, err := handleReadingSummary(context.Background(), client, ReadingSummaryInput{
		RegionIDs: []int64{2},
		Period:    "yesterday",
	})
	require.NoError(t, err)
	assert.True(t, client.lastQuery.GetWholePeriod())
	assert.Equal(t, leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_YESTERDAY, client.lastQuery.GetPeriod())
	assert.Equal(t, "America/Chicago", client.lastQuery.GetTimeZone())
	assert.True(t, out.HasData)
	assert.Equal(t, uint32(3), out.ExcludedInvalidCount)
	assert.True(t, out.PlacementInferred)
	assert.Len(t, out.Statements, 2)
	require.Len(t, out.Series, 1)
	assert.Equal(t, "C", out.Series[0].Unit)
	assert.Equal(t, 21.5, *out.Series[0].Average)
	assert.Equal(t, &Extremum{Value: 27.8, Time: maxTime.Format(time.RFC3339), SensorID: 11, SensorLabel: "South Temp"}, out.Series[0].Highest)
	assert.Equal(t, &Extremum{Value: 16.2, Time: minTime.Format(time.RFC3339), SensorID: 10, SensorLabel: "North Temp"}, out.Series[0].Lowest)
}

func TestHandleReadingSummary_NoDataStatement(t *testing.T) {
	client := &fakeLeafLabClient{
		queryResp: &leaflabapipb.QueryReadingsResponse{
			TimeZone: "UTC",
		},
	}

	out, err := handleReadingSummary(context.Background(), client, ReadingSummaryInput{
		From: "2026-05-01T00:00:00Z",
		To:   "2026-05-02T00:00:00Z",
	})
	require.NoError(t, err)
	assert.False(t, out.HasData)
	assert.Contains(t, out.Statements, "No valid readings found in the requested range.")
}

func TestHandleReadingSeries(t *testing.T) {
	t.Run("default max_points is 200 and reports bucket width and excluded count", func(t *testing.T) {
		from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
		client := &fakeLeafLabClient{
			queryResp: &leaflabapipb.QueryReadingsResponse{
				From:                 timestamppb.New(from),
				To:                   timestamppb.New(to),
				TimeZone:             "UTC",
				BucketWidth:          durationpb.New(15 * time.Minute),
				ExcludedInvalidCount: 2,
				Series: []*leaflabapipb.ReadingSeries{
					{
						Label:      "North Temp",
						SensorId:   10,
						SensorType: "temperature",
						Unit:       "C",
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(from), Average: 20.0, Min: 19.5, Max: 20.5, Count: 5},
						},
					},
				},
			},
		}

		out, err := handleReadingSeries(context.Background(), client, ReadingSeriesInput{
			SensorIDs: []int64{10},
			From:      from.Format(time.RFC3339),
			To:        to.Format(time.RFC3339),
		})
		require.NoError(t, err)
		assert.Equal(t, DefaultSeriesMaxPoints, client.lastQuery.GetMaxPoints())
		assert.Equal(t, "15m0s", out.BucketWidth)
		assert.Equal(t, uint32(2), out.ExcludedInvalidCount)
		assert.True(t, out.HasData)
		assert.Len(t, out.Series[0].Points, 1)
	})

	t.Run("refuses max_points above 1000 without calling api", func(t *testing.T) {
		client := &fakeLeafLabClient{}
		_, err := handleReadingSeries(context.Background(), client, ReadingSeriesInput{
			SensorIDs: []int64{10},
			From:      "2026-05-01T00:00:00Z",
			To:        "2026-05-02T00:00:00Z",
			MaxPoints: 1001,
		})
		require.Error(t, err)
		assert.Equal(t, 0, client.queryCalls)
	})

	t.Run("reports raw when bucket width is unset", func(t *testing.T) {
		client := &fakeLeafLabClient{
			queryResp: &leaflabapipb.QueryReadingsResponse{
				TimeZone: "UTC",
			},
		}
		out, err := handleReadingSeries(context.Background(), client, ReadingSeriesInput{
			From:      "2026-05-01T00:00:00Z",
			To:        "2026-05-02T00:00:00Z",
			MaxPoints: 1000,
		})
		require.NoError(t, err)
		assert.Equal(t, "raw", out.BucketWidth)
		assert.Equal(t, uint32(1000), out.MaxPoints)
	})
}
