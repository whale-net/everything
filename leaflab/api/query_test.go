package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// Satisfy readingQueryStore on fakeRepository so existing server_test.go tests compile unchanged.
func (f *fakeRepository) QuerySensors(context.Context, []int64) ([]querySensor, error) {
	return nil, nil
}
func (f *fakeRepository) ExistingRegionIDs(context.Context, []int64) ([]int64, error) {
	return nil, nil
}
func (f *fakeRepository) ExistingBoardIDs(context.Context, []int64) ([]int64, error) {
	return nil, nil
}
func (f *fakeRepository) ExistingSensorTypes(context.Context, []string) ([]string, error) {
	return nil, nil
}
func (f *fakeRepository) QueryRegionIntervals(context.Context, []int64, []int64, time.Time, time.Time) ([]regionInterval, error) {
	return nil, nil
}
func (f *fakeRepository) VisibleSensorTypeNames(context.Context, int64, []string) ([]string, error) {
	return nil, nil
}
func (f *fakeRepository) QueryCandidateSensorIDs(context.Context, []int64, []int64) ([]int64, error) {
	return nil, nil
}
func (f *fakeRepository) QueryMatchingSensorIDs(context.Context, []int64, []int64, []string, []regionInterval, time.Time, time.Time) ([]int64, error) {
	return nil, nil
}
func (f *fakeRepository) QueryMeasureIntervals(context.Context, []int64, time.Time, time.Time) ([]measureInterval, error) {
	return nil, nil
}
func (f *fakeRepository) HasInferredMatch(context.Context, []sensorTimeSlice, []regionInterval) (bool, error) {
	return false, nil
}
func (f *fakeRepository) QuerySeriesLocationPaths(context.Context, []seriesLocationSlice, []regionInterval, time.Time, time.Time) (map[int][]int64, error) {
	return nil, nil
}
func (f *fakeRepository) CountValidReadings(context.Context, int64, time.Time, time.Time, int) (int, error) {
	return 0, nil
}
func (f *fakeRepository) CountInvalidReadings(context.Context, int64, time.Time, time.Time) (uint32, error) {
	return 0, nil
}
func (f *fakeRepository) RawReadings(context.Context, int64, time.Time, time.Time) ([]ReadingPoint, error) {
	return nil, nil
}
func (f *fakeRepository) BucketReadings(context.Context, int64, time.Time, time.Time, []time.Time) ([]bucketAgg, error) {
	return nil, nil
}
func (f *fakeRepository) CountValidReadingsInRegions(context.Context, int64, time.Time, time.Time, []regionInterval, int) (int, error) {
	return 0, nil
}
func (f *fakeRepository) CountInvalidReadingsInRegions(context.Context, int64, time.Time, time.Time, []regionInterval) (uint32, error) {
	return 0, nil
}
func (f *fakeRepository) LatestReadingAtInRegions(context.Context, int64, time.Time, time.Time, []regionInterval) (*time.Time, error) {
	return nil, nil
}
func (f *fakeRepository) RawReadingsInRegions(context.Context, int64, time.Time, time.Time, []regionInterval) ([]ReadingPoint, error) {
	return nil, nil
}
func (f *fakeRepository) BucketReadingsInRegions(context.Context, int64, time.Time, time.Time, []regionInterval, []time.Time) ([]bucketAgg, error) {
	return nil, nil
}

type queryFakeReading struct {
	RecordedAt time.Time
	Value      float64
	Valid      bool
	RegionID   int64
}

type queryFakeRepo struct {
	mu sync.Mutex
	*fakeRepository
	sensors         map[int64]querySensor
	knownRegions    map[int64]struct{}
	knownBoards     map[int64]struct{}
	knownTypes      map[string]struct{}
	regionIntervals []regionInterval
	intervals       map[int64][]measureInterval
	readings        map[int64][]queryFakeReading
	validCounts     map[int64]int
	invalidCounts   map[int64]uint32
	invalidTimes    map[int64][]time.Time
	raw             map[int64][]ReadingPoint
	buckets         map[int64][]bucketAgg
	bucketsByFrom   map[int64]map[time.Time][]bucketAgg
	queryCalls      int
	lastBounds      []time.Time
	userTimeZones   map[int64]string
	// locationRegions is the reading-time region ids per sensor.
	locationRegions map[int64][]int64
	// boardOwners maps board_id to its owner's leaflab_user_id; absent boards
	// belong to queryDefaultOwner, and 0 means unowned.
	boardOwners      map[int64]int64
	boardHistoryFrom map[int64]time.Time
	hiddenSensors    map[int64]bool
	// regionRows are the regions; regionOwners and regionChildren follow the
	// boardOwners conventions and region_parent_history respectively.
	regionRows     map[int64]ownedRegionRow
	regionOwners   map[int64]int64
	regionChildren map[int64][]int64
	// friendBoards maps user_id to the boards shared view-only with them,
	// keyed by board_id. Owner answers take precedence over these.
	friendBoards map[int64]map[int64]VisibleBoard
	// sensorRows backs ListSensors/ListSensorTypes in the API tests.
	sensorRows []SensorSummaryRow
}

// queryDefaultOwner owns every board and region a test fixture does not place elsewhere.
const queryDefaultOwner int64 = 1

// queryCallerCtx signs in as the fixture user with the given leaflab_user_id.
func queryCallerCtx(userID int64) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: fmt.Sprintf("query-user-%d", userID)})
}

func (q *queryFakeRepo) boardOwner(boardID int64) int64 {
	if owner, ok := q.boardOwners[boardID]; ok {
		return owner
	}
	return queryDefaultOwner
}

func (q *queryFakeRepo) regionOwner(regionID int64) int64 {
	if owner, ok := q.regionOwners[regionID]; ok {
		return owner
	}
	return queryDefaultOwner
}

func (q *queryFakeRepo) Access(_ context.Context, userID int64, thing Thing) (AccessAnswer, error) {
	ans := AccessAnswer{UserID: userID, Thing: thing, Level: AccessNone}
	if userID == 0 {
		return ans, nil
	}
	ownerAnswer := func(thing Thing, from time.Time) AccessAnswer {
		a := AccessAnswer{
			UserID: userID, Thing: thing, MaySee: true, MayChange: true,
			Level: AccessChange, Disclose: allFieldClasses(),
			Grant: &GrantRef{Kind: GrantOwner},
		}
		if !from.IsZero() {
			a.Earliest = from
			a.ReadingLimit = &ReadingLimit{From: from}
		}
		return a
	}
	switch thing.Kind {
	case ThingBoard:
		candidate := false
		if _, ok := q.boardOwners[thing.ID]; ok {
			candidate = true
		}
		if _, ok := q.knownBoards[thing.ID]; ok {
			candidate = true
		}
		for _, s := range q.sensors {
			if s.BoardID == thing.ID {
				candidate = true
			}
		}
		if owner := q.boardOwner(thing.ID); candidate && owner != 0 && owner == userID {
			return ownerAnswer(thing, q.boardHistoryFrom[thing.ID]), nil
		}
		if b, ok := q.friendBoards[userID][thing.ID]; ok {
			return friendAnswer(userID, thing, b), nil
		}
	case ThingSensor:
		sensor, ok := q.sensors[thing.ID]
		if !ok || q.hiddenSensors[thing.ID] {
			return ans, nil
		}
		if owner := q.boardOwner(sensor.BoardID); owner != 0 && owner == userID {
			return ownerAnswer(thing, q.boardHistoryFrom[sensor.BoardID]), nil
		}
		if b, ok := q.friendBoards[userID][sensor.BoardID]; ok {
			return friendAnswer(userID, thing, b), nil
		}
	case ThingRegion:
		if _, ok := q.regionRows[thing.ID]; ok {
			if owner := q.regionOwner(thing.ID); owner != 0 && owner == userID {
				return ownerAnswer(thing, time.Time{}), nil
			}
		}
	}
	return ans, nil
}

func (q *queryFakeRepo) ListVisibleBoards(_ context.Context, userID int64) (map[int64]VisibleBoard, error) {
	out := map[int64]VisibleBoard{}
	if userID == 0 {
		return out, nil
	}
	boards := map[int64]struct{}{}
	for _, sensor := range q.sensors {
		boards[sensor.BoardID] = struct{}{}
	}
	for id := range q.knownBoards {
		boards[id] = struct{}{}
	}
	for id := range q.boardOwners {
		boards[id] = struct{}{}
	}
	for id := range boards {
		if q.boardOwner(id) == userID {
			v := VisibleBoard{BoardID: id, HistoryFrom: q.boardHistoryFrom[id]}
			for deviceID, boardID := range q.devices {
				if boardID == id {
					v.DeviceID = deviceID
				}
			}
			if identity, ok := q.boardIdentity[id]; ok && identity.Owner != nil {
				v.OwnerDisplayName = identity.Owner.DisplayName
			}
			out[id] = v
		}
	}
	for id, b := range q.friendBoards[userID] {
		if _, owned := out[id]; owned {
			continue
		}
		if b.AccessLevel == "" {
			b.AccessLevel = AccessView
		}
		b.Shared = true
		out[id] = b
	}
	return out, nil
}

func (q *queryFakeRepo) ListVisibleRegions(_ context.Context, userID int64) (map[int64]VisibleRegion, error) {
	if userID == 0 {
		return map[int64]VisibleRegion{}, nil
	}
	var owned []ownedRegionRow
	for id, row := range q.regionRows {
		if q.regionOwner(id) == userID {
			owned = append(owned, row)
		}
	}
	return buildVisibleRegions(owned), nil
}

func (q *queryFakeRepo) HiddenSensorIDs(_ context.Context, userID int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if userID == 0 {
		return out, nil
	}
	for id, hidden := range q.hiddenSensors {
		sensor, ok := q.sensors[id]
		if !hidden || !ok {
			continue
		}
		_, shared := q.friendBoards[userID][sensor.BoardID]
		if q.boardOwner(sensor.BoardID) == userID || shared {
			out[id] = true
		}
	}
	return out, nil
}

// VisibleSensorTypeNames reports types held by the caller's visible, non-hidden sensors.
func (q *queryFakeRepo) VisibleSensorTypeNames(_ context.Context, userID int64, names []string) ([]string, error) {
	hidden, _ := q.HiddenSensorIDs(context.Background(), userID)
	seen := map[string]bool{}
	for id, sensor := range q.sensors {
		_, shared := q.friendBoards[userID][sensor.BoardID]
		if (q.boardOwner(sensor.BoardID) != userID && !shared) || hidden[id] {
			continue
		}
		seen[sensor.SensorType] = true
		for _, iv := range q.intervals[id] {
			seen[iv.SensorType] = true
		}
	}
	var out []string
	for _, name := range names {
		if seen[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

func (q *queryFakeRepo) QuerySeriesLocationPaths(_ context.Context, slices []seriesLocationSlice, _ []regionInterval, _, _ time.Time) (map[int][]int64, error) {
	if len(q.locationRegions) == 0 {
		return nil, nil
	}
	out := make(map[int][]int64)
	for _, sl := range slices {
		if ids, ok := q.locationRegions[sl.SensorID]; ok && len(ids) > 0 {
			out[sl.SeriesIdx] = append([]int64(nil), ids...)
		}
	}
	return out, nil
}

func (q *queryFakeRepo) GetUserTimeZone(_ context.Context, userID int64) (string, error) {
	return q.userTimeZones[userID], nil
}

func newQueryFakeRepo() *queryFakeRepo {
	base := newFakeRepository()
	base.users = map[string]int64{"query-user-1": 1, "query-user-2": 2, "query-user-3": 3}
	return &queryFakeRepo{
		fakeRepository:  base,
		sensors:         map[int64]querySensor{},
		knownRegions:    map[int64]struct{}{},
		knownBoards:     map[int64]struct{}{},
		knownTypes:      map[string]struct{}{},
		intervals:       map[int64][]measureInterval{},
		readings:        map[int64][]queryFakeReading{},
		validCounts:     map[int64]int{},
		invalidCounts:   map[int64]uint32{},
		invalidTimes:    map[int64][]time.Time{},
		raw:             map[int64][]ReadingPoint{},
		buckets:         map[int64][]bucketAgg{},
		bucketsByFrom:   map[int64]map[time.Time][]bucketAgg{},
		userTimeZones:   map[int64]string{},
		locationRegions: map[int64][]int64{},
		friendBoards:    map[int64]map[int64]VisibleBoard{},
	}
}

func (q *queryFakeRepo) ExistingRegionIDs(_ context.Context, regionIDs []int64) ([]int64, error) {
	q.queryCalls++
	var out []int64
	for _, id := range regionIDs {
		if _, ok := q.knownRegions[id]; ok {
			out = append(out, id)
		}
	}
	return out, nil
}

func (q *queryFakeRepo) ExistingBoardIDs(_ context.Context, boardIDs []int64) ([]int64, error) {
	q.queryCalls++
	var out []int64
	for _, id := range boardIDs {
		if _, ok := q.knownBoards[id]; ok {
			out = append(out, id)
		}
	}
	return out, nil
}

func (q *queryFakeRepo) ExistingSensorTypes(_ context.Context, names []string) ([]string, error) {
	q.queryCalls++
	var out []string
	for _, name := range names {
		if _, ok := q.knownTypes[name]; ok {
			out = append(out, name)
		}
	}
	return out, nil
}

// QueryRegionIntervals walks regionChildren from regionIDs, descending only into ownedRegionIDs.
func (q *queryFakeRepo) QueryRegionIntervals(_ context.Context, regionIDs, ownedRegionIDs []int64, from, to time.Time) ([]regionInterval, error) {
	if len(q.regionIntervals) > 0 {
		return q.regionIntervals, nil
	}
	owned := make(map[int64]bool, len(ownedRegionIDs))
	for _, id := range ownedRegionIDs {
		owned[id] = true
	}
	var out []regionInterval
	seen := map[int64]bool{}
	queue := append([]int64(nil), regionIDs...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, regionInterval{RegionID: id, ValidFrom: from, ValidTo: to, Inferred: false})
		for _, child := range q.regionChildren[id] {
			if owned[child] {
				queue = append(queue, child)
			}
		}
	}
	return out, nil
}

func (q *queryFakeRepo) QueryCandidateSensorIDs(_ context.Context, sensorIDs, boardIDs []int64) ([]int64, error) {
	idSet := make(map[int64]struct{}, len(sensorIDs))
	for _, id := range sensorIDs {
		idSet[id] = struct{}{}
	}
	boardSet := make(map[int64]struct{}, len(boardIDs))
	for _, id := range boardIDs {
		boardSet[id] = struct{}{}
	}
	var out []int64
	for _, s := range q.sensors {
		if len(idSet) > 0 {
			if _, ok := idSet[s.SensorID]; !ok {
				continue
			}
		}
		if len(boardSet) > 0 {
			if _, ok := boardSet[s.BoardID]; !ok {
				continue
			}
		}
		out = append(out, s.SensorID)
	}
	return dedupeSortedIDs(out), nil
}

func fakeMatchesRegion(regionID int64, ts time.Time, regions []regionInterval) bool {
	if len(regions) == 0 {
		return true
	}
	for _, iv := range regions {
		if iv.RegionID == regionID && !ts.Before(iv.ValidFrom) && ts.Before(iv.ValidTo) {
			return true
		}
	}
	return false
}

func fakeMatchesExactRegion(regionID int64, ts time.Time, regions []regionInterval) bool {
	for _, iv := range regions {
		if !iv.Inferred && iv.RegionID == regionID && !ts.Before(iv.ValidFrom) && ts.Before(iv.ValidTo) {
			return true
		}
	}
	return false
}

func (q *queryFakeRepo) QueryMatchingSensorIDs(_ context.Context, sensorIDs, boardIDs []int64, sensorTypes []string, regions []regionInterval, from, to time.Time) ([]int64, error) {
	cands, _ := q.QueryCandidateSensorIDs(context.Background(), sensorIDs, boardIDs)
	typeSet := make(map[string]struct{}, len(sensorTypes))
	for _, st := range sensorTypes {
		typeSet[st] = struct{}{}
	}
	var out []int64
	for _, id := range cands {
		matched := false
		for _, r := range q.readings[id] {
			if r.RecordedAt.Before(from) || !r.RecordedAt.Before(to) {
				continue
			}
			if !fakeMatchesRegion(r.RegionID, r.RecordedAt, regions) {
				continue
			}
			if len(typeSet) > 0 {
				okType := false
				for _, iv := range q.intervals[id] {
					if !r.RecordedAt.Before(iv.ValidFrom) && r.RecordedAt.Before(iv.ValidTo) {
						if _, ok := typeSet[iv.SensorType]; ok {
							okType = true
							break
						}
					}
				}
				if !okType {
					continue
				}
			}
			matched = true
			break
		}
		if matched {
			out = append(out, id)
		}
	}
	return out, nil
}

func (q *queryFakeRepo) HasInferredMatch(_ context.Context, slices []sensorTimeSlice, regions []regionInterval) (bool, error) {
	for _, sl := range slices {
		for _, r := range q.readings[sl.SensorID] {
			if r.RecordedAt.Before(sl.From) || !r.RecordedAt.Before(sl.To) {
				continue
			}
			if fakeMatchesRegion(r.RegionID, r.RecordedAt, regions) && !fakeMatchesExactRegion(r.RegionID, r.RecordedAt, regions) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (q *queryFakeRepo) CountValidReadingsInRegions(_ context.Context, sensorID int64, from, to time.Time, regions []regionInterval, limit int) (int, error) {
	var c int
	if len(q.readings[sensorID]) > 0 {
		for _, r := range q.readings[sensorID] {
			if r.Valid && !r.RecordedAt.Before(from) && r.RecordedAt.Before(to) && fakeMatchesRegion(r.RegionID, r.RecordedAt, regions) {
				c++
			}
		}
	} else {
		return q.CountValidReadings(context.Background(), sensorID, from, to, limit)
	}
	if c > limit {
		return limit, nil
	}
	return c, nil
}

func (q *queryFakeRepo) CountInvalidReadingsInRegions(_ context.Context, sensorID int64, from, to time.Time, regions []regionInterval) (uint32, error) {
	if len(q.readings[sensorID]) > 0 {
		var c uint32
		for _, r := range q.readings[sensorID] {
			if !r.Valid && !r.RecordedAt.Before(from) && r.RecordedAt.Before(to) && fakeMatchesRegion(r.RegionID, r.RecordedAt, regions) {
				c++
			}
		}
		return c, nil
	}
	return q.CountInvalidReadings(context.Background(), sensorID, from, to)
}

func (q *queryFakeRepo) LatestReadingAtInRegions(_ context.Context, sensorID int64, from, to time.Time, regions []regionInterval) (*time.Time, error) {
	var latest *time.Time
	for _, r := range q.readings[sensorID] {
		if r.RecordedAt.Before(from) || !r.RecordedAt.Before(to) || !fakeMatchesRegion(r.RegionID, r.RecordedAt, regions) {
			continue
		}
		if latest == nil || r.RecordedAt.After(*latest) {
			at := r.RecordedAt
			latest = &at
		}
	}
	return latest, nil
}

func (q *queryFakeRepo) RawReadingsInRegions(_ context.Context, sensorID int64, from, to time.Time, regions []regionInterval) ([]ReadingPoint, error) {
	if len(q.readings[sensorID]) > 0 {
		var out []ReadingPoint
		for _, r := range q.readings[sensorID] {
			if r.Valid && !r.RecordedAt.Before(from) && r.RecordedAt.Before(to) && fakeMatchesRegion(r.RegionID, r.RecordedAt, regions) {
				out = append(out, ReadingPoint{RecordedAt: r.RecordedAt, Value: r.Value})
			}
		}
		return out, nil
	}
	return q.RawReadings(context.Background(), sensorID, from, to)
}

func (q *queryFakeRepo) BucketReadingsInRegions(_ context.Context, sensorID int64, from, to time.Time, _ []regionInterval, bounds []time.Time) ([]bucketAgg, error) {
	return q.BucketReadings(context.Background(), sensorID, from, to, bounds)
}

func (q *queryFakeRepo) QuerySensors(_ context.Context, sensorIDs []int64) ([]querySensor, error) {
	q.queryCalls++
	var out []querySensor
	// Deliberately iterate in reverse to verify handler sorts by sensor_id.
	for i := len(sensorIDs) - 1; i >= 0; i-- {
		if s, ok := q.sensors[sensorIDs[i]]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

func (q *queryFakeRepo) QueryMeasureIntervals(_ context.Context, sensorIDs []int64, from, to time.Time) ([]measureInterval, error) {
	var out []measureInterval
	for _, id := range sensorIDs {
		for _, iv := range q.intervals[id] {
			if iv.ValidFrom.Before(to) && iv.ValidTo.After(from) {
				start := iv.ValidFrom
				if start.Before(from) {
					start = from
				}
				end := iv.ValidTo
				if end.After(to) {
					end = to
				}
				out = append(out, measureInterval{
					SensorID:   iv.SensorID,
					SensorType: iv.SensorType,
					Unit:       iv.Unit,
					ValidFrom:  start,
					ValidTo:    end,
				})
			}
		}
	}
	return out, nil
}

func (q *queryFakeRepo) CountValidReadings(_ context.Context, sensorID int64, from, to time.Time, limit int) (int, error) {
	var c int
	if preset, ok := q.validCounts[sensorID]; ok {
		c = preset
	} else {
		for _, p := range q.raw[sensorID] {
			if !p.RecordedAt.Before(from) && p.RecordedAt.Before(to) {
				c++
			}
		}
	}
	if c > limit {
		return limit, nil
	}
	return c, nil
}

func (q *queryFakeRepo) CountInvalidReadings(_ context.Context, sensorID int64, from, to time.Time) (uint32, error) {
	if times, ok := q.invalidTimes[sensorID]; ok {
		var c uint32
		for _, ts := range times {
			if !ts.Before(from) && ts.Before(to) {
				c++
			}
		}
		return c, nil
	}
	return q.invalidCounts[sensorID], nil
}

func (q *queryFakeRepo) RawReadings(_ context.Context, sensorID int64, from, to time.Time) ([]ReadingPoint, error) {
	var out []ReadingPoint
	for _, p := range q.raw[sensorID] {
		if !p.RecordedAt.Before(from) && p.RecordedAt.Before(to) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (q *queryFakeRepo) BucketReadings(_ context.Context, sensorID int64, from, _ time.Time, bounds []time.Time) ([]bucketAgg, error) {
	q.mu.Lock()
	q.lastBounds = bounds
	q.mu.Unlock()
	if byFrom, ok := q.bucketsByFrom[sensorID]; ok {
		return byFrom[from], nil
	}
	return q.buckets[sensorID], nil
}

func newQueryTestServer(repo *queryFakeRepo) *LeafLabAPIServer {
	return NewLeafLabAPIServer(repo, nil, slog.Default())
}

func TestQueryReadings_Validation_InvalidArgument(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	basePB := timestamppb.New(base)
	endPB := timestamppb.New(base.Add(time.Hour))

	tooMany := make([]int64, maxSeries+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}

	reqUnknown := &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   basePB,
		To:     endPB,
	}
	// Field 99 varint 1.
	reqUnknown.ProtoReflect().SetUnknown([]byte{0x98, 0x06, 0x01})

	filterUnknown := &pb.ReadingFilter{SensorIds: []int64{1}}
	filterUnknown.ProtoReflect().SetUnknown([]byte{0x98, 0x06, 0x01})

	cases := []struct {
		name string
		req  *pb.QueryReadingsRequest
	}{
		{name: "nil request", req: nil},
		{name: "unknown field on request", req: reqUnknown},
		{
			name: "unknown field on filter",
			req: &pb.QueryReadingsRequest{
				Filter: filterUnknown,
				From:   basePB,
				To:     endPB,
			},
		},
		{
			name: "missing from",
			req: &pb.QueryReadingsRequest{
				Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
				To:     endPB,
			},
		},
		{
			name: "missing to",
			req: &pb.QueryReadingsRequest{
				Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
				From:   basePB,
			},
		},
		{
			name: "to equal from",
			req: &pb.QueryReadingsRequest{
				Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
				From:   basePB,
				To:     basePB,
			},
		},
		{
			name: "to before from",
			req: &pb.QueryReadingsRequest{
				Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
				From:   endPB,
				To:     basePB,
			},
		},
		{
			name: "nil filter",
			req: &pb.QueryReadingsRequest{
				From: basePB,
				To:   endPB,
			},
		},
		{
			name: "empty sensor_ids",
			req: &pb.QueryReadingsRequest{
				Filter: &pb.ReadingFilter{},
				From:   basePB,
				To:     endPB,
			},
		},
		{
			name: "too many distinct sensor_ids",
			req: &pb.QueryReadingsRequest{
				Filter: &pb.ReadingFilter{SensorIds: tooMany},
				From:   basePB,
				To:     endPB,
			},
		},
		{
			name: "max_points over limit",
			req: &pb.QueryReadingsRequest{
				Filter:    &pb.ReadingFilter{SensorIds: []int64{1}},
				From:      basePB,
				To:        endPB,
				MaxPoints: maxMaxPoints + 1,
			},
		},
		{
			name: "unknown time_zone",
			req: &pb.QueryReadingsRequest{
				Filter:   &pb.ReadingFilter{SensorIds: []int64{1}},
				From:     basePB,
				To:       endPB,
				TimeZone: "Mars/Olympus_Mons",
			},
		},
		{
			name: "Local time_zone rejected",
			req: &pb.QueryReadingsRequest{
				Filter:   &pb.ReadingFilter{SensorIds: []int64{1}},
				From:     basePB,
				To:       endPB,
				TimeZone: "Local",
			},
		},
		{
			name: "unsupported bucket_width",
			req: &pb.QueryReadingsRequest{
				Filter:      &pb.ReadingFilter{SensorIds: []int64{1}},
				From:        basePB,
				To:          endPB,
				BucketWidth: durationpb.New(7 * time.Minute),
			},
		},
		{
			name: "bucket_width produces more than max_points",
			req: &pb.QueryReadingsRequest{
				Filter:      &pb.ReadingFilter{SensorIds: []int64{1}},
				From:        basePB,
				To:          endPB,
				MaxPoints:   10,
				BucketWidth: durationpb.New(time.Minute),
			},
		},
		{
			name: "whole_period combined with bucket_width",
			req: &pb.QueryReadingsRequest{
				Filter:      &pb.ReadingFilter{SensorIds: []int64{1}},
				From:        basePB,
				To:          endPB,
				WholePeriod: true,
				BucketWidth: durationpb.New(time.Hour),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newQueryFakeRepo()
			srv := newQueryTestServer(repo)
			resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), tc.req)
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			assert.Equal(t, 0, repo.queryCalls, "validation must reject before querying repo")
		})
	}
}

func TestQueryReadings_NoWidthFits_InvalidArgument(t *testing.T) {
	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "temp", SensorType: "temperature", Unit: "C"}
	repo.validCounts[1] = 2

	srv := newQueryTestServer(repo)
	from := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(20 * 365 * 24 * time.Hour)

	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:    &pb.ReadingFilter{SensorIds: []int64{1}},
		From:      timestamppb.New(from),
		To:        timestamppb.New(to),
		MaxPoints: 1,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestQueryReadings_UnknownSensor_NotFound(t *testing.T) {
	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "temp", SensorType: "temperature", Unit: "C"}
	srv := newQueryTestServer(repo)

	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1, 999}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(from.Add(time.Hour)),
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Contains(t, err.Error(), "999")
}

func TestQueryReadings_Raw_SingleAndDedupeAndOrdering(t *testing.T) {
	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "temp-a", SensorType: "temperature", Unit: "C"}
	repo.sensors[2] = querySensor{SensorID: 2, BoardID: 10, Name: "hum-b", SensorType: "humidity", Unit: "%"}
	repo.invalidCounts[1] = 2
	repo.invalidCounts[2] = 3

	from := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	repo.raw[1] = []ReadingPoint{
		{RecordedAt: from.Add(1 * time.Minute), Value: 20.5},
		{RecordedAt: from.Add(4 * time.Minute), Value: 21.0},
		{RecordedAt: from.Add(10 * time.Minute), Value: 22.0}, // 6m gap > 5m minGap
	}
	// Sensor 2 intentionally has zero readings.

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{2, 1, 2, 1}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.Nil(t, resp.BucketWidth)
	assert.Equal(t, "UTC", resp.TimeZone)
	assert.True(t, resp.From.AsTime().Equal(from))
	assert.True(t, resp.To.AsTime().Equal(to))
	assert.Equal(t, uint32(5), resp.ExcludedInvalidCount)

	require.Len(t, resp.Series, 2)
	s1, s2 := resp.Series[0], resp.Series[1]
	assert.Equal(t, int64(1), s1.SensorId)
	assert.Equal(t, "temp-a", s1.Label)
	assert.Equal(t, int64(10), s1.BoardId)
	assert.Equal(t, "temperature", s1.SensorType)
	assert.Equal(t, "degC", s1.Unit)
	assert.Equal(t, minGap, s1.GapThreshold.AsDuration())
	assert.Equal(t, uint32(2), s1.ExcludedInvalidCount)
	require.Len(t, s1.Points, 3)

	assert.Equal(t, 20.5, s1.Points[0].Average)
	assert.Equal(t, 20.5, s1.Points[0].Min)
	assert.Equal(t, 20.5, s1.Points[0].Max)
	assert.Equal(t, uint32(1), s1.Points[0].Count)
	assert.False(t, s1.Points[0].GapBefore)
	assert.False(t, s1.Points[1].GapBefore)
	assert.True(t, s1.Points[2].GapBefore)

	assert.Equal(t, int64(2), s2.SensorId)
	assert.Equal(t, "hum-b", s2.Label)
	assert.Empty(t, s2.Points)
	assert.Equal(t, uint32(3), s2.ExcludedInvalidCount)
}

func TestQueryReadings_AutoBucketSharedWidthAndOver30Days(t *testing.T) {
	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "s1", SensorType: "temp", Unit: "C"}
	repo.sensors[2] = querySensor{SensorID: 2, BoardID: 10, Name: "s2", SensorType: "temp", Unit: "C"}
	repo.validCounts[1] = 2 // would fit raw
	repo.validCounts[2] = 5000

	from := time.Date(2025, 1, 1, 0, 15, 0, 0, time.UTC)
	to := from.Add(400 * 24 * time.Hour) // > 30 days, allowed
	repo.buckets[1] = []bucketAgg{
		{Index: 0, Avg: 10, Min: 9, Max: 11, Count: 5},
		{Index: 2, Avg: 12, Min: 11, Max: 13, Count: 4},
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:    &pb.ReadingFilter{SensorIds: []int64{1, 2}},
		From:      timestamppb.New(from),
		To:        timestamppb.New(to),
		MaxPoints: 1000,
	})
	require.NoError(t, err)
	require.NotNil(t, resp.BucketWidth)
	w := resp.BucketWidth.AsDuration()
	assert.True(t, isValidBucketWidth(w))

	require.Len(t, resp.Series, 2)
	s1 := resp.Series[0]
	assert.Equal(t, w, s1.GapThreshold.AsDuration())
	require.Len(t, s1.Points, 2)
	// First bucket starts before from, so clamped to from.
	assert.True(t, s1.Points[0].Time.AsTime().Equal(from))
	assert.False(t, s1.Points[0].GapBefore)
	assert.True(t, s1.Points[1].GapBefore)
	assert.Equal(t, float64(10), s1.Points[0].Average)
	assert.Equal(t, float64(9), s1.Points[0].Min)
	assert.Equal(t, float64(11), s1.Points[0].Max)
	assert.Equal(t, uint32(5), s1.Points[0].Count)
}

func TestQueryReadings_ExplicitBucketWidthAndDSTGap(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	// Spring-forward day in New York: 2026-03-08 is 23 hours long.
	from := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	to := time.Date(2026, 3, 10, 0, 0, 0, 0, loc)

	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "s1", SensorType: "temp", Unit: "C"}
	repo.buckets[1] = []bucketAgg{
		{Index: 0, Avg: 1, Min: 1, Max: 1, Count: 1},
		{Index: 1, Avg: 2, Min: 2, Max: 2, Count: 1},
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{1}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		BucketWidth: durationpb.New(24 * time.Hour),
		TimeZone:    "America/New_York",
	})
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", resp.TimeZone)
	assert.Equal(t, 24*time.Hour, resp.BucketWidth.AsDuration())
	require.Len(t, resp.Series, 1)
	require.Len(t, resp.Series[0].Points, 2)
	// Consecutive buckets across the 23h DST day must NOT be marked as a gap.
	assert.False(t, resp.Series[0].Points[1].GapBefore)
}

func TestQueryReadings_MaxSeriesWithDuplicates_Succeeds(t *testing.T) {
	repo := newQueryFakeRepo()
	ids := make([]int64, 0, maxSeries+5)
	for i := 1; i <= maxSeries; i++ {
		id := int64(i)
		repo.sensors[id] = querySensor{SensorID: id, BoardID: 1, Name: "s", SensorType: "t", Unit: "u"}
		ids = append(ids, id)
	}
	ids = append(ids, 1, 2, 3, 4, 5) // duplicates

	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: ids},
		From:   timestamppb.New(from),
		To:     timestamppb.New(from.Add(time.Hour)),
	})
	require.NoError(t, err)
	assert.Len(t, resp.Series, maxSeries)
}

func TestQueryReadings_PeriodValidationAndZonePrecedence(t *testing.T) {
	base := time.Date(2026, 5, 13, 15, 30, 0, 0, time.UTC)
	basePB := timestamppb.New(base)
	endPB := timestamppb.New(base.Add(time.Hour))

	t.Run("period plus from refused", func(t *testing.T) {
		repo := newQueryFakeRepo()
		srv := newQueryTestServer(repo)
		resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
			From:   basePB,
			Period: pb.CalendarPeriod_CALENDAR_PERIOD_TODAY,
		})
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		assert.Equal(t, 0, repo.queryCalls)
	})

	t.Run("period plus to refused", func(t *testing.T) {
		repo := newQueryFakeRepo()
		srv := newQueryTestServer(repo)
		resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
			To:     endPB,
			Period: pb.CalendarPeriod_CALENDAR_PERIOD_TODAY,
		})
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		assert.Equal(t, 0, repo.queryCalls)
	})

	t.Run("neither period nor from/to refused", func(t *testing.T) {
		repo := newQueryFakeRepo()
		srv := newQueryTestServer(repo)
		resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		})
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		assert.Equal(t, 0, repo.queryCalls)
	})

	t.Run("zone precedence: request > saved > UTC", func(t *testing.T) {
		repo := newQueryFakeRepo()
		repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "temp", SensorType: "temperature", Unit: "degC"}
		repo.users["sub-alice"] = 1
		repo.userTimeZones[1] = "America/New_York"
		repo.users["sub-bob"] = 2
		repo.sensors[2] = querySensor{SensorID: 2, BoardID: 20, Name: "bob-temp", SensorType: "temperature", Unit: "degC"}
		repo.boardOwners = map[int64]int64{10: 1, 20: 2}

		srv := newQueryTestServer(repo)
		srv.now = func() time.Time { return base }

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)
		chiLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		aliceCtx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})
		bobCtx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-bob"})

		// 1. Request zone wins over saved zone.
		resp, err := srv.QueryReadings(aliceCtx, &pb.QueryReadingsRequest{
			Filter:   &pb.ReadingFilter{SensorIds: []int64{1}},
			Period:   pb.CalendarPeriod_CALENDAR_PERIOD_TODAY,
			TimeZone: "America/Chicago",
		})
		require.NoError(t, err)
		assert.Equal(t, "America/Chicago", resp.TimeZone)
		assert.True(t, resp.From.AsTime().Equal(time.Date(2026, time.May, 13, 0, 0, 0, 0, chiLoc)))
		assert.True(t, resp.To.AsTime().Equal(time.Date(2026, time.May, 14, 0, 0, 0, 0, chiLoc)))

		// 2. Saved zone used when request omits time_zone.
		resp, err = srv.QueryReadings(aliceCtx, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
			Period: pb.CalendarPeriod_CALENDAR_PERIOD_TODAY,
		})
		require.NoError(t, err)
		assert.Equal(t, "America/New_York", resp.TimeZone)
		assert.True(t, resp.From.AsTime().Equal(time.Date(2026, time.May, 13, 0, 0, 0, 0, nyLoc)))
		assert.True(t, resp.To.AsTime().Equal(time.Date(2026, time.May, 14, 0, 0, 0, 0, nyLoc)))

		// 3. UTC fallback when caller has no saved zone.
		resp, err = srv.QueryReadings(bobCtx, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{2}},
			Period: pb.CalendarPeriod_CALENDAR_PERIOD_TODAY,
		})
		require.NoError(t, err)
		assert.Equal(t, "UTC", resp.TimeZone)
		assert.True(t, resp.From.AsTime().Equal(time.Date(2026, time.May, 13, 0, 0, 0, 0, time.UTC)))
		assert.True(t, resp.To.AsTime().Equal(time.Date(2026, time.May, 14, 0, 0, 0, 0, time.UTC)))

		// 4. Unauthenticated callers are refused before any reading is read.
		resp, err = srv.QueryReadings(context.Background(), &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
			Period: pb.CalendarPeriod_CALENDAR_PERIOD_TODAY,
		})
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.Equal(t, codes.Unauthenticated, status.Code(err))
	})
}

func TestQueryReadings_SplitsOnUnitAndTypeChange(t *testing.T) {
	repo := newQueryFakeRepo()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "probe", SensorType: "humidity", Unit: "%"}
	repo.intervals[1] = []measureInterval{
		{SensorID: 1, SensorType: "temperature", Unit: "C", ValidFrom: from, ValidTo: mid},
		{SensorID: 1, SensorType: "humidity", Unit: "%RH", ValidFrom: mid, ValidTo: to},
	}
	repo.raw[1] = []ReadingPoint{
		{RecordedAt: from.Add(5 * time.Minute), Value: 21.0},
		{RecordedAt: from.Add(15 * time.Minute), Value: 22.0},
		{RecordedAt: mid.Add(5 * time.Minute), Value: 55.0},
	}
	repo.invalidTimes[1] = []time.Time{
		from.Add(10 * time.Minute),
		mid.Add(10 * time.Minute),
		mid.Add(12 * time.Minute),
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.Equal(t, uint32(3), resp.ExcludedInvalidCount)
	require.Len(t, resp.Series, 2)

	assert.Equal(t, "temperature", resp.Series[0].SensorType)
	assert.Equal(t, "degC", resp.Series[0].Unit)
	assert.Equal(t, uint32(1), resp.Series[0].ExcludedInvalidCount)
	require.Len(t, resp.Series[0].Points, 2)
	assert.Equal(t, 21.0, resp.Series[0].Points[0].Average)
	assert.Equal(t, 22.0, resp.Series[0].Points[1].Average)

	assert.Equal(t, "humidity", resp.Series[1].SensorType)
	assert.Equal(t, "pct", resp.Series[1].Unit)
	assert.Equal(t, uint32(2), resp.Series[1].ExcludedInvalidCount)
	require.Len(t, resp.Series[1].Points, 1)
	assert.Equal(t, 55.0, resp.Series[1].Points[0].Average)
}

func TestQueryReadings_RespellingStaysOneSeriesRawAndBucketed(t *testing.T) {
	repo := newQueryFakeRepo()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "temp", SensorType: "temperature", Unit: "degC"}
	repo.intervals[1] = []measureInterval{
		{SensorID: 1, SensorType: "temperature", Unit: "C", ValidFrom: from, ValidTo: mid},
		{SensorID: 1, SensorType: "temperature", Unit: "°C", ValidFrom: mid, ValidTo: to},
	}
	repo.raw[1] = []ReadingPoint{
		{RecordedAt: from.Add(10 * time.Minute), Value: 20.0},
		{RecordedAt: mid.Add(10 * time.Minute), Value: 24.0},
	}

	srv := newQueryTestServer(repo)

	// Raw mode
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	assert.Equal(t, "temperature", resp.Series[0].SensorType)
	assert.Equal(t, "degC", resp.Series[0].Unit)
	require.Len(t, resp.Series[0].Points, 2)
	assert.Equal(t, 20.0, resp.Series[0].Points[0].Average)
	assert.Equal(t, 24.0, resp.Series[0].Points[1].Average)

	// Bucketed mode where one 1h bucket straddles the respelling timestamp.
	repo.bucketsByFrom[1] = map[time.Time][]bucketAgg{
		from: {{Index: 0, Avg: 20.0, Min: 19.0, Max: 21.0, Count: 2}},
		mid:  {{Index: 0, Avg: 26.0, Min: 25.0, Max: 27.0, Count: 1}},
	}
	bresp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{1}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		BucketWidth: durationpb.New(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, bresp.Series, 1)
	require.Len(t, bresp.Series[0].Points, 1)
	assert.InDelta(t, 22.0, bresp.Series[0].Points[0].Average, 1e-9)
	assert.Equal(t, 19.0, bresp.Series[0].Points[0].Min)
	assert.Equal(t, 27.0, bresp.Series[0].Points[0].Max)
	assert.Equal(t, uint32(3), bresp.Series[0].Points[0].Count)
}

func TestQueryReadings_MaxSeriesAppliesAfterSplit(t *testing.T) {
	repo := newQueryFakeRepo()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	ids := make([]int64, 0, maxSeries)
	for i := 1; i <= maxSeries; i++ {
		id := int64(i)
		repo.sensors[id] = querySensor{SensorID: id, BoardID: 1, Name: "s", SensorType: "temperature", Unit: "degC"}
		ids = append(ids, id)
	}
	// Split sensor 1 into two non-empty series -> total maxSeries+1.
	repo.intervals[1] = []measureInterval{
		{SensorID: 1, SensorType: "temperature", Unit: "degC", ValidFrom: from, ValidTo: mid},
		{SensorID: 1, SensorType: "temperature", Unit: "degF", ValidFrom: mid, ValidTo: to},
	}
	repo.raw[1] = []ReadingPoint{
		{RecordedAt: from.Add(5 * time.Minute), Value: 20.0},
		{RecordedAt: mid.Add(5 * time.Minute), Value: 68.0},
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: ids},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Contains(t, err.Error(), "too many series")
}
func TestQueryReadings_EmptySensorUsesCurrentTypeAndUnit(t *testing.T) {
	repo := newQueryFakeRepo()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "empty", SensorType: "humidity", Unit: "%RH"}
	repo.intervals[1] = []measureInterval{
		{SensorID: 1, SensorType: "temperature", Unit: "C", ValidFrom: from, ValidTo: mid},
		{SensorID: 1, SensorType: "humidity", Unit: "%RH", ValidFrom: mid, ValidTo: to},
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	assert.Equal(t, "humidity", resp.Series[0].SensorType)
	assert.Equal(t, "pct", resp.Series[0].Unit)
	assert.Empty(t, resp.Series[0].Points)
}

func TestQueryReadings_UnknownFilters_NotFound(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	cases := []struct {
		name   string
		filter *pb.ReadingFilter
		want   string
	}{
		{
			name:   "unknown region",
			filter: &pb.ReadingFilter{RegionIds: []int64{99}},
			want:   "99",
		},
		{
			name:   "unknown board",
			filter: &pb.ReadingFilter{BoardIds: []int64{88}},
			want:   "88",
		},
		{
			name:   "unknown sensor type",
			filter: &pb.ReadingFilter{SensorTypes: []string{"barometric"}},
			want:   "barometric",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newQueryFakeRepo()
			srv := newQueryTestServer(repo)
			resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
				Filter: tc.filter,
				From:   timestamppb.New(from),
				To:     timestamppb.New(to),
			})
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, codes.NotFound, status.Code(err))
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestQueryReadings_FilterCombinationsAndZeroPointSemantics(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	repo := newQueryFakeRepo()
	repo.knownBoards[1] = struct{}{}
	repo.knownBoards[2] = struct{}{}
	repo.regionRows = map[int64]ownedRegionRow{10: {RegionID: 10, Name: "Region 10"}}
	repo.knownTypes["temperature"] = struct{}{}
	repo.knownTypes["humidity"] = struct{}{}

	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 1, Name: "b1-temp-empty", SensorType: "temperature", Unit: "degC"}
	repo.sensors[2] = querySensor{SensorID: 2, BoardID: 2, Name: "b2-temp-empty", SensorType: "temperature", Unit: "degC"}
	repo.sensors[3] = querySensor{SensorID: 3, BoardID: 1, Name: "b1-hum-empty", SensorType: "humidity", Unit: "pct"}

	srv := newQueryTestServer(repo)

	// Explicitly listed sensor_ids with board_ids & sensor_types (no region filter) keeps matching zero-point series.
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{
			SensorIds:   []int64{1, 2, 3},
			BoardIds:    []int64{1},
			SensorTypes: []string{"temperature"},
		},
		From: timestamppb.New(from),
		To:   timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	assert.Equal(t, int64(1), resp.Series[0].SensorId)
	assert.Empty(t, resp.Series[0].Points)

	// With a region filter, zero-point explicitly listed sensors are NOT returned.
	rresp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{
			SensorIds: []int64{1},
			RegionIds: []int64{10},
		},
		From: timestamppb.New(from),
		To:   timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.Empty(t, rresp.Series)
	assert.False(t, rresp.PlacementInferred)
}

func TestQueryReadings_MaxSeriesRefusesFilteredOverflow(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	repo := newQueryFakeRepo()
	repo.knownBoards[1] = struct{}{}
	for i := 1; i <= maxSeries+1; i++ {
		id := int64(i)
		repo.sensors[id] = querySensor{SensorID: id, BoardID: 1, Name: "s", SensorType: "temperature", Unit: "degC"}
		repo.readings[id] = []queryFakeReading{{RecordedAt: from.Add(time.Minute), Value: 20, Valid: true}}
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{1}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Contains(t, err.Error(), "too many series")
}

func TestQueryReadings_GroupingAverage_EqualWeightPerSensorAndExtremes(t *testing.T) {
	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Hour)

	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "fast-sensor", SensorType: "temperature", Unit: "C"}
	repo.sensors[2] = querySensor{SensorID: 2, BoardID: 11, Name: "slow-sensor", SensorType: "temperature", Unit: "degC"}

	minT := from.Add(5 * time.Minute)
	maxT := from.Add(12 * time.Minute)
	// Bucket 0: sensor 1 has 100 readings averaging 10.0; sensor 2 has 1 reading of 20.0.
	// Equal weight per sensor => (10.0 + 20.0) / 2 = 15.0 (NOT (1000+20)/101).
	repo.buckets[1] = []bucketAgg{
		{Index: 0, Avg: 10.0, Min: 8.0, MinTime: minT, Max: 12.0, MaxTime: from.Add(6 * time.Minute), Count: 100},
	}
	repo.buckets[2] = []bucketAgg{
		{Index: 0, Avg: 20.0, Min: 20.0, MinTime: maxT, Max: 20.0, MaxTime: maxT, Count: 1},
	}
	repo.invalidCounts[1] = 2
	repo.invalidCounts[2] = 1

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:   &pb.ReadingFilter{SensorIds: []int64{1, 2}},
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		Grouping: pb.Grouping_GROUPING_AVERAGE,
	})
	require.NoError(t, err)
	// Always bucketed even though raw would fit max_points.
	require.NotNil(t, resp.BucketWidth)
	assert.False(t, resp.KeptApart)
	assert.Equal(t, uint32(3), resp.ExcludedInvalidCount)

	require.Len(t, resp.Series, 1)
	s := resp.Series[0]
	assert.Equal(t, "temperature average (degC)", s.Label)
	assert.Equal(t, int64(0), s.SensorId)
	assert.Equal(t, int64(0), s.BoardId)
	assert.Equal(t, "temperature", s.SensorType)
	assert.Equal(t, "degC", s.Unit)
	assert.Equal(t, uint32(3), s.ExcludedInvalidCount)

	require.Len(t, s.Points, 1)
	pt := s.Points[0]
	assert.InDelta(t, 15.0, pt.Average, 1e-9)
	assert.Equal(t, 8.0, pt.Min)
	assert.True(t, pt.MinTime.AsTime().Equal(minT))
	assert.Equal(t, int64(1), pt.MinSensorId)
	assert.Equal(t, "fast-sensor", pt.MinSensorLabel)
	assert.Equal(t, 20.0, pt.Max)
	assert.True(t, pt.MaxTime.AsTime().Equal(maxT))
	assert.Equal(t, int64(2), pt.MaxSensorId)
	assert.Equal(t, "slow-sensor", pt.MaxSensorLabel)
	assert.Equal(t, uint32(101), pt.Count)
	assert.Equal(t, uint32(2), pt.SensorCount)
}

func TestQueryReadings_GroupingAverage_IncompatibleAndUnknownUnitsKeptApart(t *testing.T) {
	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 1, Name: "s-c", SensorType: "temperature", Unit: "degC"}
	repo.sensors[2] = querySensor{SensorID: 2, BoardID: 1, Name: "s-f", SensorType: "temperature", Unit: "degF"}
	repo.sensors[3] = querySensor{SensorID: 3, BoardID: 1, Name: "s-u1", SensorType: "temperature", Unit: "widgets"}
	repo.sensors[4] = querySensor{SensorID: 4, BoardID: 1, Name: "s-u2", SensorType: "temperature", Unit: "widgets"}
	for id := int64(1); id <= 4; id++ {
		repo.buckets[id] = []bucketAgg{
			{Index: 0, Avg: float64(id * 10), Min: float64(id * 10), MinTime: from.Add(time.Minute), Max: float64(id * 10), MaxTime: from.Add(time.Minute), Count: 1},
		}
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{1, 2, 3, 4}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		BucketWidth: durationpb.New(time.Hour),
		Grouping:    pb.Grouping_GROUPING_AVERAGE,
	})
	require.NoError(t, err)
	assert.True(t, resp.KeptApart)
	require.Len(t, resp.Series, 4)

	assert.Equal(t, "temperature average (degC)", resp.Series[0].Label)
	assert.Equal(t, "degC", resp.Series[0].Unit)
	assert.Equal(t, "temperature average (degF)", resp.Series[1].Label)
	assert.Equal(t, "degF", resp.Series[1].Unit)
	assert.Equal(t, "temperature average (widgets)", resp.Series[2].Label)
	assert.Equal(t, int64(3), resp.Series[2].Points[0].MinSensorId)
	assert.Equal(t, "temperature average (widgets)", resp.Series[3].Label)
	assert.Equal(t, int64(4), resp.Series[3].Points[0].MinSensorId)
}

func TestQueryReadings_WholePeriodAndEmpty(t *testing.T) {
	from := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Hour)
	minT := from.Add(15 * time.Minute)
	maxT := from.Add(90 * time.Minute)

	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "temp-1", SensorType: "temperature", Unit: "degC"}
	repo.buckets[1] = []bucketAgg{
		{Index: 0, Avg: 19.0, Min: 10.0, MinTime: minT, Max: 100.0, MaxTime: maxT, Count: 10},
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{1}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		WholePeriod: true,
	})
	require.NoError(t, err)
	assert.Nil(t, resp.BucketWidth)
	require.Equal(t, []time.Time{from, to}, repo.lastBounds)
	require.Len(t, resp.Series, 1)
	require.Len(t, resp.Series[0].Points, 1)
	pt := resp.Series[0].Points[0]
	assert.True(t, pt.Time.AsTime().Equal(from))
	assert.InDelta(t, 19.0, pt.Average, 1e-9)
	assert.Equal(t, uint32(10), pt.Count)
	assert.Equal(t, uint32(1), pt.SensorCount)
	assert.Equal(t, int64(1), pt.MinSensorId)
	assert.Equal(t, "temp-1", pt.MinSensorLabel)
	assert.True(t, pt.MinTime.AsTime().Equal(minT))
	assert.Equal(t, int64(1), pt.MaxSensorId)
	assert.Equal(t, "temp-1", pt.MaxSensorLabel)
	assert.True(t, pt.MaxTime.AsTime().Equal(maxT))

	// Empty GROUPING_AVERAGE returns no series, never a zero point.
	emptyRepo := newQueryFakeRepo()
	emptyRepo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "empty", SensorType: "temperature", Unit: "degC"}
	emptySrv := newQueryTestServer(emptyRepo)
	emptyResp, err := emptySrv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{1}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		Grouping:    pb.Grouping_GROUPING_AVERAGE,
		WholePeriod: true,
	})
	require.NoError(t, err)
	assert.Nil(t, emptyResp.BucketWidth)
	assert.False(t, emptyResp.KeptApart)
	assert.Empty(t, emptyResp.Series)
}

func TestQueryReadings_SeriesPaging_OverMaxSeriesNoDropsNoDuplicates(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	total := maxSeries + 25

	repo := newQueryFakeRepo()
	repo.knownBoards[1] = struct{}{}
	repo.knownBoards[2] = struct{}{}
	for i := 1; i <= total; i++ {
		id := int64(i)
		boardID := int64(1 + (i % 2))
		sensorType := "temperature"
		unit := "degC"
		if i%3 == 0 {
			sensorType = "humidity"
			unit = "%"
		}
		repo.sensors[id] = querySensor{
			SensorID:   id,
			BoardID:    boardID,
			BoardName:  "board",
			Name:       "sensor",
			SensorType: sensorType,
			Unit:       unit,
		}
		repo.readings[id] = []queryFakeReading{{RecordedAt: from.Add(time.Minute), Value: float64(i), Valid: true}}
	}

	srv := newQueryTestServer(repo)
	seen := make(map[int64]bool, total)
	var ordered []*pb.ReadingSeries
	token := ""
	pages := 0
	for {
		resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
			Filter:    &pb.ReadingFilter{BoardIds: []int64{1, 2}},
			From:      timestamppb.New(from),
			To:        timestamppb.New(to),
			PageSize:  40,
			PageToken: token,
		})
		require.NoError(t, err)
		assert.Equal(t, uint32(total), resp.TotalSeriesCount)
		pages++
		for _, s := range resp.Series {
			assert.False(t, seen[s.SensorId], "duplicate sensor_id %d across pages", s.SensorId)
			seen[s.SensorId] = true
			ordered = append(ordered, s)
		}
		if resp.NextPageToken == "" {
			break
		}
		token = resp.NextPageToken
	}

	assert.Equal(t, total, len(seen))
	assert.Greater(t, pages, 3)
	for i := 1; i < len(ordered); i++ {
		a, b := ordered[i-1], ordered[i]
		lessOrEq := a.SensorType < b.SensorType ||
			(a.SensorType == b.SensorType && a.Unit < b.Unit) ||
			(a.SensorType == b.SensorType && a.Unit == b.Unit && a.BoardId < b.BoardId) ||
			(a.SensorType == b.SensorType && a.Unit == b.Unit && a.BoardId == b.BoardId && a.SensorId < b.SensorId)
		assert.True(t, lessOrEq, "series order violated at %d: (%s,%s,%d,%d) vs (%s,%s,%d,%d)",
			i, a.SensorType, a.Unit, a.BoardId, a.SensorId, b.SensorType, b.Unit, b.BoardId, b.SensorId)
	}
}

func TestQueryReadings_SeriesPaging_CapsPageSizeAtMaxSeries(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	total := maxSeries + 5

	repo := newQueryFakeRepo()
	ids := make([]int64, 0, total)
	for i := 1; i <= total; i++ {
		id := int64(i)
		ids = append(ids, id)
		repo.sensors[id] = querySensor{SensorID: id, BoardID: 1, BoardName: "b1", Name: "s", SensorType: "temperature", Unit: "degC"}
	}

	srv := newQueryTestServer(repo)
	page1, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:   &pb.ReadingFilter{SensorIds: ids},
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		PageSize: uint32(maxSeries + 50),
	})
	require.NoError(t, err)
	assert.Len(t, page1.Series, maxSeries)
	assert.Equal(t, uint32(total), page1.TotalSeriesCount)
	require.NotEmpty(t, page1.NextPageToken)

	page2, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:    &pb.ReadingFilter{SensorIds: ids},
		From:      timestamppb.New(from),
		To:        timestamppb.New(to),
		PageSize:  uint32(maxSeries + 50),
		PageToken: page1.NextPageToken,
	})
	require.NoError(t, err)
	assert.Len(t, page2.Series, 5)
	assert.Equal(t, uint32(total), page2.TotalSeriesCount)
	assert.Empty(t, page2.NextPageToken)
}

func TestQueryReadings_SeriesPaging_InvalidAndMismatchedTokens(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Hour)

	repo := newQueryFakeRepo()
	for i := int64(1); i <= 5; i++ {
		repo.sensors[i] = querySensor{SensorID: i, BoardID: 1, BoardName: "b1", Name: "s", SensorType: "temperature", Unit: "degC"}
	}
	srv := newQueryTestServer(repo)

	page1, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{1, 2, 3, 4, 5}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		BucketWidth: durationpb.New(time.Minute * 5),
		PageSize:    2,
	})
	require.NoError(t, err)
	require.NotEmpty(t, page1.NextPageToken)

	cases := []struct {
		name string
		req  *pb.QueryReadingsRequest
	}{
		{
			name: "token without page_size",
			req: &pb.QueryReadingsRequest{
				Filter:      &pb.ReadingFilter{SensorIds: []int64{1, 2, 3, 4, 5}},
				From:        timestamppb.New(from),
				To:          timestamppb.New(to),
				BucketWidth: durationpb.New(time.Minute * 5),
				PageToken:   page1.NextPageToken,
			},
		},
		{
			name: "malformed token",
			req: &pb.QueryReadingsRequest{
				Filter:    &pb.ReadingFilter{SensorIds: []int64{1, 2, 3, 4, 5}},
				From:      timestamppb.New(from),
				To:        timestamppb.New(to),
				PageSize:  2,
				PageToken: "!!!not-base64!!!",
			},
		},
		{
			name: "negative offset token",
			req: &pb.QueryReadingsRequest{
				Filter:      &pb.ReadingFilter{SensorIds: []int64{1, 2, 3, 4, 5}},
				From:        timestamppb.New(from),
				To:          timestamppb.New(to),
				BucketWidth: durationpb.New(time.Minute * 5),
				PageSize:    2,
				PageToken:   encodeSeriesPageToken(-1, pageWindowFingerprint(from, to, 5*time.Minute, false)),
			},
		},
		{
			name: "mismatched from",
			req: &pb.QueryReadingsRequest{
				Filter:      &pb.ReadingFilter{SensorIds: []int64{1, 2, 3, 4, 5}},
				From:        timestamppb.New(from.Add(time.Minute)),
				To:          timestamppb.New(to),
				BucketWidth: durationpb.New(time.Minute * 5),
				PageSize:    2,
				PageToken:   page1.NextPageToken,
			},
		},
		{
			name: "mismatched to",
			req: &pb.QueryReadingsRequest{
				Filter:      &pb.ReadingFilter{SensorIds: []int64{1, 2, 3, 4, 5}},
				From:        timestamppb.New(from),
				To:          timestamppb.New(to.Add(time.Minute)),
				BucketWidth: durationpb.New(time.Minute * 5),
				PageSize:    2,
				PageToken:   page1.NextPageToken,
			},
		},
		{
			name: "mismatched bucket_width",
			req: &pb.QueryReadingsRequest{
				Filter:      &pb.ReadingFilter{SensorIds: []int64{1, 2, 3, 4, 5}},
				From:        timestamppb.New(from),
				To:          timestamppb.New(to),
				BucketWidth: durationpb.New(time.Minute * 15),
				PageSize:    2,
				PageToken:   page1.NextPageToken,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), tc.req)
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
}

func TestQueryReadings_GroupingAverage_OverMaxSeriesSucceedsWithoutPaging(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	total := maxSeries + 10

	repo := newQueryFakeRepo()
	repo.knownBoards[1] = struct{}{}
	for i := 1; i <= total; i++ {
		id := int64(i)
		repo.sensors[id] = querySensor{SensorID: id, BoardID: 1, BoardName: "b1", Name: "s", SensorType: "temperature", Unit: "degC"}
		repo.readings[id] = []queryFakeReading{{RecordedAt: from.Add(time.Minute), Value: 20.0, Valid: true}}
		repo.buckets[id] = []bucketAgg{{Index: 0, Avg: 20.0, Min: 20.0, MinTime: from.Add(time.Minute), Max: 20.0, MaxTime: from.Add(time.Minute), Count: 1}}
	}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:   &pb.ReadingFilter{BoardIds: []int64{1}},
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		Grouping: pb.Grouping_GROUPING_AVERAGE,
	})
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	assert.Equal(t, uint32(1), resp.TotalSeriesCount)
	assert.Empty(t, resp.NextPageToken)
	assert.Equal(t, uint32(total), resp.Series[0].Points[0].SensorCount)
}

func TestQueryReadings_SeriesIdentityMetadata(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	repo := newQueryFakeRepo()
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, BoardName: "Greenhouse Board", Name: "Air Temp", SensorType: "temperature", Unit: "degC"}
	repo.sensors[2] = querySensor{SensorID: 2, BoardID: 10, BoardName: "Greenhouse Board", Name: "Unplaced Probe", SensorType: "temperature", Unit: "degC"}
	farm := int64(10)
	repo.regionRows = map[int64]ownedRegionRow{
		10: {RegionID: 10, Name: "Farm"},
		11: {RegionID: 11, Name: "Barn", ParentID: &farm},
		12: {RegionID: 12, Name: "Greenhouse", ParentID: &farm},
	}
	repo.locationRegions[1] = []int64{11, 12}

	srv := newQueryTestServer(repo)
	resp, err := srv.QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1, 2}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.Series, 2)
	assert.Equal(t, "Air Temp", resp.Series[0].SensorName)
	assert.Equal(t, "Greenhouse Board", resp.Series[0].BoardName)
	assert.Equal(t, []string{"Farm / Barn", "Farm / Greenhouse"}, resp.Series[0].LocationPaths)
	assert.Equal(t, "Unplaced Probe", resp.Series[1].SensorName)
	assert.Equal(t, "Greenhouse Board", resp.Series[1].BoardName)
	assert.Empty(t, resp.Series[1].LocationPaths)
}

// omit_location_paths drops the paths and leaves the figures unchanged.
func TestQueryReadings_OmitLocationPaths(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	repo := newQueryFakeRepo()
	repo.sensors = map[int64]querySensor{1: {SensorID: 1, Name: "a"}, 2: {SensorID: 2, Name: "b"}}
	repo.buckets = map[int64][]bucketAgg{1: {{Avg: 1, Count: 1}}, 2: {{Avg: 2, Count: 1}}}
	resp, err := newQueryTestServer(repo).QueryReadings(queryCallerCtx(queryDefaultOwner), &pb.QueryReadingsRequest{
		Filter:            &pb.ReadingFilter{SensorIds: []int64{1, 2}},
		From:              timestamppb.New(base),
		To:                timestamppb.New(base.Add(time.Hour)),
		WholePeriod:       true,
		OmitLocationPaths: true,
	})
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 2)
	for i, series := range resp.GetSeries() {
		assert.Empty(t, series.GetLocationPaths())
		require.Len(t, series.GetPoints(), 1)
		assert.EqualValues(t, i+1, series.GetPoints()[0].GetAverage())
	}
}
