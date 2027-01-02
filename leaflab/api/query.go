package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// readingQueryStore is the subset of *Repository methods QueryReadings uses.
type readingQueryStore interface {
	QuerySensors(ctx context.Context, sensorIDs []int64) ([]querySensor, error)
	ExistingRegionIDs(ctx context.Context, regionIDs []int64) ([]int64, error)
	ExistingBoardIDs(ctx context.Context, boardIDs []int64) ([]int64, error)
	ExistingSensorTypes(ctx context.Context, names []string) ([]string, error)
	QueryRegionIntervals(ctx context.Context, regionIDs, ownedRegionIDs []int64, from, to time.Time) ([]regionInterval, error)
	VisibleSensorTypeNames(ctx context.Context, userID int64, names []string) ([]string, error)
	QueryCandidateSensorIDs(ctx context.Context, sensorIDs, boardIDs []int64) ([]int64, error)
	QueryMatchingSensorIDs(ctx context.Context, sensorIDs, boardIDs []int64, sensorTypes []string, regions []regionInterval, from, to time.Time) ([]int64, error)
	QueryMeasureIntervals(ctx context.Context, sensorIDs []int64, from, to time.Time) ([]measureInterval, error)
	HasInferredMatch(ctx context.Context, slices []sensorTimeSlice, regions []regionInterval) (bool, error)
	QuerySeriesLocationPaths(ctx context.Context, slices []seriesLocationSlice, regions []regionInterval, from, to time.Time) (map[int][]int64, error)
	CountValidReadings(ctx context.Context, sensorID int64, from, to time.Time, limit int) (int, error)
	CountInvalidReadings(ctx context.Context, sensorID int64, from, to time.Time) (uint32, error)
	RawReadings(ctx context.Context, sensorID int64, from, to time.Time) ([]ReadingPoint, error)
	BucketReadings(ctx context.Context, sensorID int64, from, to time.Time, bounds []time.Time) ([]bucketAgg, error)
	CountValidReadingsInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval, limit int) (int, error)
	CountInvalidReadingsInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval) (uint32, error)
	LatestReadingAtInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval) (*time.Time, error)
	RawReadingsInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval) ([]ReadingPoint, error)
	BucketReadingsInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval, bounds []time.Time) ([]bucketAgg, error)
}

type seriesKey struct {
	sensorType string
	unit       string
}

type seriesPlan struct {
	sensor      querySensor
	sensorType  string
	unit        string
	firstFrom   time.Time
	slices      []timeRange
	regions     []regionInterval
	hasExcluded bool
	excluded    uint32
	hasValid    bool
	validCount  int
}

// groupSensorIntervals groups a sensor's historical measure intervals by
// (sensorType, canonicalUnit), ordered by earliest slice start time.
// If intervals is empty, a single fallback group covering [from, to) uses the
// sensor's current type and unit.
func groupSensorIntervals(sensor querySensor, intervals []measureInterval, from, to time.Time) []seriesPlan {
	if len(intervals) == 0 {
		return []seriesPlan{{
			sensor:     sensor,
			sensorType: sensor.SensorType,
			unit:       seriesUnit(sensor.SensorType, sensor.Unit),
			firstFrom:  from,
			slices:     []timeRange{{From: from, To: to}},
		}}
	}

	byKey := make(map[seriesKey]int)
	var plans []seriesPlan
	for _, iv := range intervals {
		if !iv.ValidTo.After(iv.ValidFrom) {
			continue
		}
		u := seriesUnit(iv.SensorType, iv.Unit)
		key := seriesKey{sensorType: iv.SensorType, unit: u}
		sl := timeRange{From: iv.ValidFrom, To: iv.ValidTo}
		if idx, ok := byKey[key]; ok {
			plans[idx].slices = append(plans[idx].slices, sl)
			if sl.From.Before(plans[idx].firstFrom) {
				plans[idx].firstFrom = sl.From
			}
			continue
		}
		byKey[key] = len(plans)
		plans = append(plans, seriesPlan{
			sensor:     sensor,
			sensorType: iv.SensorType,
			unit:       u,
			firstFrom:  sl.From,
			slices:     []timeRange{sl},
		})
	}

	if len(plans) == 0 {
		return []seriesPlan{{
			sensor:     sensor,
			sensorType: sensor.SensorType,
			unit:       seriesUnit(sensor.SensorType, sensor.Unit),
			firstFrom:  from,
			slices:     []timeRange{{From: from, To: to}},
		}}
	}

	for i := range plans {
		sort.Slice(plans[i].slices, func(a, b int) bool {
			return plans[i].slices[a].From.Before(plans[i].slices[b].From)
		})
	}
	sort.Slice(plans, func(i, j int) bool {
		if !plans[i].firstFrom.Equal(plans[j].firstFrom) {
			return plans[i].firstFrom.Before(plans[j].firstFrom)
		}
		if plans[i].sensorType != plans[j].sensorType {
			return plans[i].sensorType < plans[j].sensorType
		}
		return plans[i].unit < plans[j].unit
	})
	return plans
}

func (s *LeafLabAPIServer) countValidSlices(ctx context.Context, sensorID int64, slices []timeRange, regions []regionInterval, limit int) (int, error) {
	total := 0
	for _, sl := range slices {
		remaining := limit - total
		if remaining <= 0 {
			return limit, nil
		}
		var (
			c   int
			err error
		)
		if len(regions) == 0 {
			c, err = s.repo.CountValidReadings(ctx, sensorID, sl.From, sl.To, remaining)
		} else {
			c, err = s.repo.CountValidReadingsInRegions(ctx, sensorID, sl.From, sl.To, regions, remaining)
		}
		if err != nil {
			return 0, err
		}
		total += c
	}
	return total, nil
}

func (s *LeafLabAPIServer) countInvalidSlices(ctx context.Context, sensorID int64, slices []timeRange, regions []regionInterval) (uint32, error) {
	var total uint32
	for _, sl := range slices {
		var (
			c   uint32
			err error
		)
		if len(regions) == 0 {
			c, err = s.repo.CountInvalidReadings(ctx, sensorID, sl.From, sl.To)
		} else {
			c, err = s.repo.CountInvalidReadingsInRegions(ctx, sensorID, sl.From, sl.To, regions)
		}
		if err != nil {
			return 0, err
		}
		total += c
	}
	return total, nil
}

// bucketConcurrency bounds the database connections one query holds at once.
const bucketConcurrency = 4

// bucketSeries buckets each planned series, running a few at a time. Each
// series scans its own readings, so wall time otherwise grows with the count.
func (s *LeafLabAPIServer) bucketSeries(ctx context.Context, plans []seriesPlan, regions []regionInterval, bounds []time.Time) ([][]bucketAgg, error) {
	out := make([][]bucketAgg, len(plans))
	errs := make([]error, len(plans))
	slots := make(chan struct{}, bucketConcurrency)
	var wg sync.WaitGroup
	for i, p := range plans {
		if len(p.slices) == 0 {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			buckets, err := s.bucketSlices(ctx, p.sensor.SensorID, p.slices, p.regions, bounds)
			if err != nil {
				errs[i] = fmt.Errorf("bucket readings for sensor %d: %w", p.sensor.SensorID, err)
			}
			out[i] = buckets
		})
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

func (s *LeafLabAPIServer) rawSlices(ctx context.Context, sensorID int64, slices []timeRange, regions []regionInterval) ([]ReadingPoint, error) {
	var out []ReadingPoint
	for _, sl := range slices {
		var (
			pts []ReadingPoint
			err error
		)
		if len(regions) == 0 {
			pts, err = s.repo.RawReadings(ctx, sensorID, sl.From, sl.To)
		} else {
			pts, err = s.repo.RawReadingsInRegions(ctx, sensorID, sl.From, sl.To, regions)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, pts...)
	}
	return out, nil
}

func (s *LeafLabAPIServer) bucketSlices(ctx context.Context, sensorID int64, slices []timeRange, regions []regionInterval, bounds []time.Time) ([]bucketAgg, error) {
	if len(slices) == 1 {
		if len(regions) == 0 {
			return s.repo.BucketReadings(ctx, sensorID, slices[0].From, slices[0].To, bounds)
		}
		return s.repo.BucketReadingsInRegions(ctx, sensorID, slices[0].From, slices[0].To, regions, bounds)
	}
	merged := make(map[int]bucketAgg)
	for _, sl := range slices {
		var (
			buckets []bucketAgg
			err     error
		)
		if len(regions) == 0 {
			buckets, err = s.repo.BucketReadings(ctx, sensorID, sl.From, sl.To, bounds)
		} else {
			buckets, err = s.repo.BucketReadingsInRegions(ctx, sensorID, sl.From, sl.To, regions, bounds)
		}
		if err != nil {
			return nil, err
		}
		for _, b := range buckets {
			cur, ok := merged[b.Index]
			if !ok {
				merged[b.Index] = b
				continue
			}
			totalCount := cur.Count + b.Count
			cur.Avg = (cur.Avg*float64(cur.Count) + b.Avg*float64(b.Count)) / float64(totalCount)
			if b.Min < cur.Min || (b.Min == cur.Min && isEarlierExtreme(b.MinTime, cur.MinTime, sensorID, sensorID)) {
				cur.Min = b.Min
				cur.MinTime = b.MinTime
			}
			if b.Max > cur.Max || (b.Max == cur.Max && isEarlierExtreme(b.MaxTime, cur.MaxTime, sensorID, sensorID)) {
				cur.Max = b.Max
				cur.MaxTime = b.MaxTime
			}
			cur.Count = totalCount
			merged[b.Index] = cur
		}
	}
	out := make([]bucketAgg, 0, len(merged))
	for _, b := range merged {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

func isValidBucketWidth(d time.Duration) bool {
	for _, w := range bucketWidths {
		if d == w {
			return true
		}
	}
	return false
}

// hasExcludedSharedQueryContent reports whether shared content matching a
// broad filter exists but was left out by the own-only default.
func (s *LeafLabAPIServer) hasExcludedSharedQueryContent(ctx context.Context, visibleBoards map[int64]VisibleBoard, locationSensors map[int64]VisibleSensor, hidden map[int64]bool, sensorTypes []string, regions []regionInterval, from, to time.Time) (bool, error) {
	var sharedBoardIDs []int64
	for id, b := range visibleBoards {
		if b.Shared {
			sharedBoardIDs = append(sharedBoardIDs, id)
		}
	}
	if len(sharedBoardIDs) > 0 {
		sort.Slice(sharedBoardIDs, func(i, j int) bool { return sharedBoardIDs[i] < sharedBoardIDs[j] })
		ids, err := s.repo.QueryMatchingSensorIDs(ctx, nil, sharedBoardIDs, sensorTypes, regions, from, to)
		if err != nil {
			return false, err
		}
		for _, id := range ids {
			if !hidden[id] {
				return true, nil
			}
		}
	}
	for id, vs := range locationSensors {
		rf, rt, ok := windowBounds(from, to, vs.Limit)
		if !ok {
			continue
		}
		effective, _, _, denied, err := s.effectiveLocationRegions(ctx, vs, regions, from, to)
		if err != nil {
			return false, err
		}
		if denied {
			continue
		}
		ids, err := s.repo.QueryMatchingSensorIDs(ctx, []int64{id}, nil, sensorTypes, effective, rf, rt)
		if err != nil {
			return false, err
		}
		if len(ids) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// seriesOwnerFor names the owner and access level of a series, whether it is
// served through a board or only through a household location share (M17-05).
func seriesOwnerFor(sensor querySensor, boards map[int64]VisibleBoard, locations map[int64]VisibleSensor) (string, string) {
	if vs, ok := locations[sensor.SensorID]; ok {
		return vs.OwnerDisplayName, string(AccessView)
	}
	b := boards[sensor.BoardID]
	return b.OwnerDisplayName, boardAccessLevelString(b)
}

// appendLocationOwners adds owner entries for location-shared sensors to an
// owner list without duplicating existing entries.
func appendLocationOwners(owners []*pb.ContentOwner, names map[string]bool) []*pb.ContentOwner {
	seen := map[string]bool{}
	for _, o := range owners {
		seen[o.GetOwnerDisplayName()+"|"+o.GetAccessLevel()] = true
	}
	for name := range names {
		key := name + "|" + string(AccessView)
		if seen[key] {
			continue
		}
		seen[key] = true
		owners = append(owners, &pb.ContentOwner{OwnerDisplayName: name, AccessLevel: string(AccessView)})
	}
	sort.Slice(owners, func(i, j int) bool {
		if owners[i].GetOwnerDisplayName() != owners[j].GetOwnerDisplayName() {
			return owners[i].GetOwnerDisplayName() < owners[j].GetOwnerDisplayName()
		}
		return owners[i].GetAccessLevel() < owners[j].GetAccessLevel()
	})
	return owners
}

func dedupeSortedIDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	sorted := make([]int64, len(ids))
	copy(sorted, ids)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	out := sorted[:1]
	for _, id := range sorted[1:] {
		if id != out[len(out)-1] {
			out = append(out, id)
		}
	}
	return out
}

func dedupeSortedStrings(vals []string) []string {
	if len(vals) == 0 {
		return nil
	}
	sorted := make([]string, len(vals))
	copy(sorted, vals)
	sort.Strings(sorted)
	out := sorted[:1]
	for _, v := range sorted[1:] {
		if v != out[len(out)-1] {
			out = append(out, v)
		}
	}
	return out
}

func filterMeasureIntervalsByType(intervals []measureInterval, allowed map[string]struct{}) []measureInterval {
	if len(allowed) == 0 {
		return intervals
	}
	var out []measureInterval
	for _, iv := range intervals {
		if _, ok := allowed[iv.SensorType]; ok {
			out = append(out, iv)
		}
	}
	return out
}

func isEarlierExtreme(candTime, curTime time.Time, candID, curID int64) bool {
	if !candTime.IsZero() && !curTime.IsZero() && !candTime.Equal(curTime) {
		return candTime.Before(curTime)
	}
	if !candTime.IsZero() && curTime.IsZero() {
		return true
	}
	if candTime.IsZero() && !curTime.IsZero() {
		return false
	}
	return candID < curID
}

type avgGroupKey struct {
	sensorType string
	unit       string
	sensorID   int64 // 0 for known units; owning sensor id for unknown units
}

type avgGroup struct {
	key   avgGroupKey
	plans []seriesPlan
}

type avgBucketAcc struct {
	index               int
	sumOfMeans          float64
	sensorCount         uint32
	totalCount          uint32
	min                 float64
	minTime             time.Time
	minSensorID         int64
	minSensorLabel      string
	minOwnerDisplayName string
	max                 float64
	maxTime             time.Time
	maxSensorID         int64
	maxSensorLabel      string
	maxOwnerDisplayName string
}

func groupPlansForAverage(planned []seriesPlan) []avgGroup {
	byKey := make(map[avgGroupKey]int)
	var groups []avgGroup
	for _, p := range planned {
		_, known := canonicalUnit(p.sensorType, p.unit)
		key := avgGroupKey{
			sensorType: p.sensorType,
			unit:       p.unit,
		}
		if !known {
			key.sensorID = p.sensor.SensorID
		}
		if idx, ok := byKey[key]; ok {
			groups[idx].plans = append(groups[idx].plans, p)
			continue
		}
		byKey[key] = len(groups)
		groups = append(groups, avgGroup{key: key, plans: []seriesPlan{p}})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].key.sensorType != groups[j].key.sensorType {
			return groups[i].key.sensorType < groups[j].key.sensorType
		}
		if groups[i].key.unit != groups[j].key.unit {
			return groups[i].key.unit < groups[j].key.unit
		}
		return groups[i].key.sensorID < groups[j].key.sensorID
	})
	return groups
}

func sortSeriesPlans(plans []seriesPlan) {
	sort.Slice(plans, func(i, j int) bool {
		if plans[i].sensorType != plans[j].sensorType {
			return plans[i].sensorType < plans[j].sensorType
		}
		if plans[i].unit != plans[j].unit {
			return plans[i].unit < plans[j].unit
		}
		if plans[i].sensor.BoardID != plans[j].sensor.BoardID {
			return plans[i].sensor.BoardID < plans[j].sensor.BoardID
		}
		if plans[i].sensor.SensorID != plans[j].sensor.SensorID {
			return plans[i].sensor.SensorID < plans[j].sensor.SensorID
		}
		return plans[i].firstFrom.Before(plans[j].firstFrom)
	})
}

type seriesPageToken struct {
	Offset      int    `json:"o"`
	Fingerprint string `json:"fp"`
}

func pageWindowFingerprint(from, to time.Time, width time.Duration, wholePeriod bool) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d|%d|%d|%t", from.UnixNano(), to.UnixNano(), width.Nanoseconds(), wholePeriod)))
	return hex.EncodeToString(h[:8])
}

func encodeSeriesPageToken(offset int, fp string) string {
	b, _ := json.Marshal(seriesPageToken{Offset: offset, Fingerprint: fp})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeSeriesPageToken(token, expectedFP string) (int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, fmt.Errorf("invalid page_token encoding")
	}
	var cur seriesPageToken
	if err := json.Unmarshal(raw, &cur); err != nil {
		return 0, fmt.Errorf("invalid page_token payload")
	}
	if cur.Offset < 0 {
		return 0, fmt.Errorf("invalid page_token offset")
	}
	if cur.Fingerprint != expectedFP {
		return 0, fmt.Errorf("page_token does not match query window")
	}
	return cur.Offset, nil
}

// clampMeasureIntervals clips each interval to start no earlier than from, dropping
// those that end at or before it.
func clampMeasureIntervals(intervals []measureInterval, from time.Time) []measureInterval {
	var out []measureInterval
	for _, iv := range intervals {
		if iv.ValidFrom.Before(from) {
			iv.ValidFrom = from
		}
		if iv.ValidTo.After(iv.ValidFrom) {
			out = append(out, iv)
		}
	}
	return out
}

// limitRegionIntervals narrows reading-time region intervals to a location
// grant's window (M17-05): only intervals whose region is one of limit's
// RegionIDs and which overlap [From, To) survive, clipped to it. Inferred
// intervals are dropped, so readings that match only through inferred tree
// history are withheld. A nil or unlimited limit returns intervals unchanged.
func limitRegionIntervals(intervals []regionInterval, limit *ReadingLimit) []regionInterval {
	if !limit.Limited() {
		return intervals
	}
	var allowed map[int64]bool
	if len(limit.RegionIDs) > 0 {
		allowed = make(map[int64]bool, len(limit.RegionIDs))
		for _, id := range limit.RegionIDs {
			allowed[id] = true
		}
	}
	out := make([]regionInterval, 0, len(intervals))
	for _, iv := range intervals {
		if iv.Inferred {
			continue
		}
		if allowed != nil && !allowed[iv.RegionID] {
			continue
		}
		if !limit.From.IsZero() && iv.ValidFrom.Before(limit.From) {
			iv.ValidFrom = limit.From
		}
		if limit.To != nil && iv.ValidTo.After(*limit.To) {
			iv.ValidTo = *limit.To
		}
		if iv.ValidTo.After(iv.ValidFrom) {
			out = append(out, iv)
		}
	}
	return out
}

// effectiveLocationRegions computes the reading-time region intervals one
// location-shared sensor may read over [from, to), already narrowed by the
// share's window and intersected with any requested region filter. denied is
// true when no reading can be visible.
func (s *LeafLabAPIServer) effectiveLocationRegions(ctx context.Context, vs VisibleSensor, requested []regionInterval, from, to time.Time) (intervals []regionInterval, clippedFrom, clippedTo time.Time, denied bool, err error) {
	clippedFrom, clippedTo, ok := windowBounds(from, to, vs.Limit)
	if !ok {
		return nil, clippedFrom, clippedTo, true, nil
	}
	intervals, err = s.repo.QueryRegionIntervals(ctx, vs.RootRegionIDs, vs.Limit.RegionIDs, clippedFrom, clippedTo)
	if err != nil {
		return nil, clippedFrom, clippedTo, false, err
	}
	intervals = limitRegionIntervals(intervals, vs.Limit)
	if len(requested) > 0 {
		intervals = intersectRegionIntervals(intervals, requested)
	}
	return intervals, clippedFrom, clippedTo, len(intervals) == 0, nil
}

// intersectRegionIntervals keeps the overlap of two interval sets for the same
// region ids.
func intersectRegionIntervals(a, b []regionInterval) []regionInterval {
	var out []regionInterval
	for _, x := range a {
		for _, y := range b {
			if x.RegionID != y.RegionID {
				continue
			}
			from := x.ValidFrom
			if y.ValidFrom.After(from) {
				from = y.ValidFrom
			}
			to := x.ValidTo
			if y.ValidTo.Before(to) {
				to = y.ValidTo
			}
			if to.After(from) {
				out = append(out, regionInterval{RegionID: x.RegionID, ValidFrom: from, ValidTo: to, Inferred: x.Inferred || y.Inferred})
			}
		}
	}
	return out
}

// clampMeasureIntervalsRange clips each interval to [from, to), dropping those
// that do not overlap it.
func clampMeasureIntervalsRange(intervals []measureInterval, from, to time.Time) []measureInterval {
	var out []measureInterval
	for _, iv := range intervals {
		if iv.ValidFrom.Before(from) {
			iv.ValidFrom = from
		}
		if iv.ValidTo.After(to) {
			iv.ValidTo = to
		}
		if iv.ValidTo.After(iv.ValidFrom) {
			out = append(out, iv)
		}
	}
	return out
}

// ownedLocationPaths maps each series index's reading-time region ids to the paths
// of the caller's own regions. Regions owned by others contribute no path.
func ownedLocationPaths(regionIDsByIdx map[int][]int64, owned map[int64]VisibleRegion) map[int][]string {
	out := make(map[int][]string, len(regionIDsByIdx))
	for idx, ids := range regionIDsByIdx {
		var paths []string
		for _, id := range ids {
			if r, ok := owned[id]; ok {
				paths = append(paths, r.Path)
			}
		}
		if len(paths) == 0 {
			continue
		}
		sort.Strings(paths)
		out[idx] = dedupeSortedStrings(paths)
	}
	return out
}

// matchingSensorIDsByStart selects sensors by their readings with one repository
// call per distinct ownership start, so a board's readings before its start never
// select a sensor. A full-history caller makes a single call over [from, to).
func (s *LeafLabAPIServer) matchingSensorIDsByStart(ctx context.Context, sensorIDs, boardIDs []int64, sensorTypes []string, regions []regionInterval, visibleBoards map[int64]VisibleBoard, from, to time.Time) ([]int64, error) {
	boardsByStart := make(map[int64][]int64)
	starts := make(map[int64]time.Time)
	for _, id := range boardIDs {
		start := visibleBoards[id].Clamp(from)
		key := start.UnixNano()
		boardsByStart[key] = append(boardsByStart[key], id)
		starts[key] = start
	}
	keys := make([]int64, 0, len(starts))
	for key := range starts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	seen := make(map[int64]struct{})
	var out []int64
	for _, key := range keys {
		start := starts[key]
		if !start.Before(to) {
			continue
		}
		ids, err := s.repo.QueryMatchingSensorIDs(ctx, sensorIDs, boardsByStart[key], sensorTypes, regions, start, to)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				out = append(out, id)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

// QueryReadings returns labelled reading series for one or more sensors over
// [from, to), either raw or bucketed at a single shared width. Only the caller's
// own boards, sensors and regions are read, and each sensor's readings start no
// earlier than the caller's ownership of its board. Named ids the caller cannot
// see get the same NotFound as ids that do not exist.
func (s *LeafLabAPIServer) QueryReadings(ctx context.Context, req *pb.QueryReadingsRequest) (*pb.QueryReadingsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	if len(req.ProtoReflect().GetUnknown()) > 0 {
		return nil, status.Error(codes.InvalidArgument, "unknown fields are not allowed on QueryReadingsRequest")
	}
	if req.Filter != nil && len(req.Filter.ProtoReflect().GetUnknown()) > 0 {
		return nil, status.Error(codes.InvalidArgument, "unknown fields are not allowed on ReadingFilter")
	}

	hasPeriod := req.Period != pb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED
	hasBounds := req.From != nil || req.To != nil
	if hasPeriod && hasBounds {
		return nil, status.Error(codes.InvalidArgument, "period cannot be combined with from or to")
	}
	if !hasPeriod && (req.From == nil || req.To == nil) {
		return nil, status.Error(codes.InvalidArgument, "either period or both from and to are required")
	}

	var from, to time.Time
	if !hasPeriod {
		if err := req.From.CheckValid(); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid from timestamp: %v", err)
		}
		if err := req.To.CheckValid(); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid to timestamp: %v", err)
		}
		from = req.From.AsTime()
		to = req.To.AsTime()
		if !to.After(from) {
			return nil, status.Error(codes.InvalidArgument, "to must be after from")
		}
	}

	if req.Filter == nil ||
		(len(req.Filter.SensorIds) == 0 &&
			len(req.Filter.RegionIds) == 0 &&
			len(req.Filter.BoardIds) == 0 &&
			len(req.Filter.SensorTypes) == 0) {
		return nil, status.Error(codes.InvalidArgument, "filter must specify at least one of sensor_ids, region_ids, board_ids, or sensor_types")
	}
	sensorIDs := dedupeSortedIDs(req.Filter.SensorIds)
	regionIDs := dedupeSortedIDs(req.Filter.RegionIds)
	boardIDs := dedupeSortedIDs(req.Filter.BoardIds)
	sensorTypes := dedupeSortedStrings(req.Filter.SensorTypes)

	isAverage := req.Grouping == pb.Grouping_GROUPING_AVERAGE
	isPaged := req.PageSize > 0
	if req.PageToken != "" && !isPaged {
		return nil, status.Error(codes.InvalidArgument, "page_token requires page_size > 0")
	}

	if !isPaged && !isAverage && len(regionIDs) == 0 && len(boardIDs) == 0 && len(sensorTypes) == 0 && len(sensorIDs) > maxSeries {
		return nil, status.Errorf(codes.InvalidArgument, "too many distinct sensor_ids: %d exceeds limit %d", len(sensorIDs), maxSeries)
	}

	maxPoints := defaultMaxPoints
	if req.MaxPoints > 0 {
		if req.MaxPoints > maxMaxPoints {
			return nil, status.Errorf(codes.InvalidArgument, "max_points %d exceeds limit %d", req.MaxPoints, maxMaxPoints)
		}
		maxPoints = int(req.MaxPoints)
	}

	tzName := req.TimeZone
	if tzName == "" {
		if _, ok := grpcauth.ClaimsFromContext(ctx); ok {
			userID, err := s.callerUserIDForRead(ctx)
			if err != nil {
				return nil, err
			}
			if userID > 0 {
				saved, err := s.repo.GetUserTimeZone(ctx, userID)
				if err != nil {
					return nil, status.Errorf(codes.Internal, "get user time zone: %v", err)
				}
				tzName = saved
			}
		}
	}
	if tzName == "" {
		tzName = "UTC"
	}
	loc, err := loadZone(tzName)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	if hasPeriod {
		nowFn := s.now
		if nowFn == nil {
			nowFn = time.Now
		}
		from, to, err = resolvePeriod(req.Period, nowFn(), loc)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}

	var requestedWidth time.Duration
	hasRequestedWidth := req.BucketWidth != nil
	if req.WholePeriod && hasRequestedWidth {
		return nil, status.Error(codes.InvalidArgument, "whole_period cannot be combined with bucket_width")
	}
	if hasRequestedWidth {
		if err := req.BucketWidth.CheckValid(); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid bucket_width: %v", err)
		}
		requestedWidth = req.BucketWidth.AsDuration()
		if !isValidBucketWidth(requestedWidth) {
			return nil, status.Errorf(codes.InvalidArgument, "unsupported bucket_width %s", requestedWidth)
		}
		if n := bucketCount(from, to, requestedWidth, loc); n > maxPoints {
			return nil, status.Errorf(codes.InvalidArgument, "bucket_width %s produces %d buckets, exceeding max_points %d", requestedWidth, n, maxPoints)
		}
	}

	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	visibleBoards, err := s.repo.ListVisibleBoards(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible boards: %v", err)
	}
	ownedRegions, err := s.repo.ListVisibleRegions(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible regions: %v", err)
	}
	allLocationSensors, err := s.repo.ListVisibleSensors(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible sensors: %v", err)
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}
	canSeeAnySensor := func(sensorID, boardID int64) bool {
		_, onBoard := visibleBoards[boardID]
		_, onLocation := allLocationSensors[sensorID]
		return (onBoard && !hidden[sensorID]) || onLocation
	}

	// Named ids the caller cannot see share the NotFound answer of ids that do not exist.
	var explicitSensors []querySensor
	if len(sensorIDs) > 0 {
		explicitSensors, err = s.repo.QuerySensors(ctx, sensorIDs)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "query sensors: %v", err)
		}
		found := make(map[int64]struct{}, len(explicitSensors))
		for _, sensor := range explicitSensors {
			if canSeeAnySensor(sensor.SensorID, sensor.BoardID) {
				found[sensor.SensorID] = struct{}{}
			}
		}
		for _, id := range sensorIDs {
			if _, ok := found[id]; !ok {
				return nil, status.Errorf(codes.NotFound, "sensor %d not found", id)
			}
		}
	}
	namedSharedBoards := map[int64]bool{}
	for _, id := range boardIDs {
		v, ok := visibleBoards[id]
		if !ok {
			return nil, status.Errorf(codes.NotFound, "board %d not found", id)
		}
		if v.Shared {
			namedSharedBoards[id] = true
		}
	}
	namedSharedSensorBoards := map[int64]bool{}
	for _, sensor := range explicitSensors {
		if canSeeAnySensor(sensor.SensorID, sensor.BoardID) && visibleBoards[sensor.BoardID].Shared {
			namedSharedSensorBoards[sensor.BoardID] = true
		}
	}
	includeShared := req.GetIncludeShared()
	scopedBoards := scopedVisibleBoards(visibleBoards, includeShared, namedSharedBoards, namedSharedSensorBoards)
	namedSharedRegions := map[int64]bool{}
	for _, id := range regionIDs {
		if r, ok := ownedRegions[id]; ok && r.Shared {
			namedSharedRegions[id] = true
		}
	}
	scopedLocationSensors := map[int64]VisibleSensor{}
	for id, vs := range allLocationSensors {
		if includeShared {
			scopedLocationSensors[id] = vs
			continue
		}
		if len(sensorIDs) > 0 && slices.Contains(sensorIDs, id) {
			scopedLocationSensors[id] = vs
			continue
		}
		for rid := range namedSharedRegions {
			if vs.Limit != nil && slices.Contains(vs.Limit.RegionIDs, rid) {
				scopedLocationSensors[id] = vs
				break
			}
		}
	}
	canSeeSensor := func(sensorID, boardID int64) bool {
		_, onBoard := scopedBoards[boardID]
		_, onLocation := scopedLocationSensors[sensorID]
		return (onBoard && !hidden[sensorID]) || onLocation
	}
	// Without board_ids the board filter is every board in the caller's scope.
	boardFilter := boardIDs
	if len(boardIDs) == 0 {
		boardFilter = make([]int64, 0, len(scopedBoards))
		for id := range scopedBoards {
			boardFilter = append(boardFilter, id)
		}
		sort.Slice(boardFilter, func(i, j int) bool { return boardFilter[i] < boardFilter[j] })
	}
	ownedRegionIDs := make([]int64, 0, len(ownedRegions))
	for id := range ownedRegions {
		ownedRegionIDs = append(ownedRegionIDs, id)
	}
	sort.Slice(ownedRegionIDs, func(i, j int) bool { return ownedRegionIDs[i] < ownedRegionIDs[j] })
	for _, id := range regionIDs {
		if _, ok := ownedRegions[id]; !ok {
			return nil, status.Errorf(codes.NotFound, "region %d not found", id)
		}
	}
	allowedTypes := make(map[string]struct{}, len(sensorTypes))
	if len(sensorTypes) > 0 {
		visibleTypes, err := s.repo.VisibleSensorTypeNames(ctx, readerID, sensorTypes)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "query sensor types: %v", err)
		}
		found := make(map[string]struct{}, len(visibleTypes))
		for _, name := range visibleTypes {
			found[name] = struct{}{}
		}
		for _, name := range sensorTypes {
			if _, ok := found[name]; !ok {
				return nil, status.Errorf(codes.NotFound, "sensor type %q not found", name)
			}
			allowedTypes[name] = struct{}{}
		}
	}

	var regions []regionInterval
	if len(regionIDs) > 0 {
		regions, err = s.repo.QueryRegionIntervals(ctx, regionIDs, ownedRegionIDs, from, to)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "query region intervals: %v", err)
		}
	}
	sharedLeftOut := false
	if !includeShared && len(boardIDs) == 0 && len(sensorIDs) == 0 && len(namedSharedRegions) == 0 {
		sharedLeftOut, err = s.hasExcludedSharedQueryContent(ctx, visibleBoards, allLocationSensors, hidden, sensorTypes, regions, from, to)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "check shared content: %v", err)
		}
	}

	// A caller with no boards or location-shared sensors in scope has nothing to read.
	if len(boardFilter) == 0 && len(scopedLocationSensors) == 0 {
		return &pb.QueryReadingsResponse{
			Series:        []*pb.ReadingSeries{},
			From:          timestamppb.New(from),
			To:            timestamppb.New(to),
			TimeZone:      tzName,
			SharedLeftOut: sharedLeftOut,
		}, nil
	}

	var selectedIDs []int64
	if len(regionIDs) > 0 || len(sensorIDs) == 0 {
		selectedIDs, err = s.matchingSensorIDsByStart(ctx, sensorIDs, boardFilter, sensorTypes, regions, scopedBoards, from, to)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "query matching sensors: %v", err)
		}
		for id, vs := range scopedLocationSensors {
			if len(sensorIDs) > 0 && !slices.Contains(sensorIDs, id) {
				continue
			}
			rf, rt, ok := windowBounds(from, to, vs.Limit)
			if !ok {
				continue
			}
			effective, _, _, denied, err := s.effectiveLocationRegions(ctx, vs, regions, from, to)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "query location region intervals: %v", err)
			}
			if denied {
				continue
			}
			ids, err := s.repo.QueryMatchingSensorIDs(ctx, []int64{id}, nil, sensorTypes, effective, rf, rt)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "query matching location sensors: %v", err)
			}
			selectedIDs = append(selectedIDs, ids...)
		}
	} else {
		selectedIDs, err = s.repo.QueryCandidateSensorIDs(ctx, sensorIDs, boardFilter)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "query candidate sensors: %v", err)
		}
		for id := range scopedLocationSensors {
			if slices.Contains(sensorIDs, id) {
				selectedIDs = append(selectedIDs, id)
			}
		}
	}
	selectedIDs = dedupeSortedIDs(selectedIDs)

	var sensors []querySensor
	if len(selectedIDs) > 0 {
		loaded, err := s.repo.QuerySensors(ctx, selectedIDs)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "query selected sensors: %v", err)
		}
		for _, sensor := range loaded {
			if canSeeSensor(sensor.SensorID, sensor.BoardID) {
				sensors = append(sensors, sensor)
			}
		}
		sort.Slice(sensors, func(i, j int) bool { return sensors[i].SensorID < sensors[j].SensorID })
	}

	var intervals []measureInterval
	if len(sensors) > 0 {
		visibleIDs := make([]int64, len(sensors))
		for i, sensor := range sensors {
			visibleIDs[i] = sensor.SensorID
		}
		intervals, err = s.repo.QueryMeasureIntervals(ctx, visibleIDs, from, to)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "query measure intervals: %v", err)
		}
	}
	intervalsBySensor := make(map[int64][]measureInterval, len(sensors))
	for _, iv := range intervals {
		intervalsBySensor[iv.SensorID] = append(intervalsBySensor[iv.SensorID], iv)
	}

	var planned []seriesPlan
	for _, sensor := range sensors {
		// Readings before the caller's ownership or outside a location share's
		// window are never read.
		locSensor, isLocation := scopedLocationSensors[sensor.SensorID]
		sFrom := from
		sTo := to
		sensorRegions := regions
		denied := false
		if isLocation {
			effective, rf, rt, d, err := s.effectiveLocationRegions(ctx, locSensor, regions, from, to)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "query location region intervals: %v", err)
			}
			sensorRegions, sFrom, sTo, denied = effective, rf, rt, d
		} else {
			sFrom = visibleBoards[sensor.BoardID].Clamp(from)
		}
		windowEmpty := denied || !sFrom.Before(sTo)
		var rawIntervals []measureInterval
		if isLocation {
			rawIntervals = clampMeasureIntervalsRange(intervalsBySensor[sensor.SensorID], sFrom, sTo)
		} else {
			rawIntervals = clampMeasureIntervals(intervalsBySensor[sensor.SensorID], sFrom)
		}
		filteredIntervals := filterMeasureIntervalsByType(rawIntervals, allowedTypes)
		if len(allowedTypes) > 0 {
			if len(rawIntervals) > 0 && len(filteredIntervals) == 0 {
				continue
			}
			if len(rawIntervals) == 0 {
				if _, ok := allowedTypes[sensor.SensorType]; !ok {
					continue
				}
			}
		}

		groups := groupSensorIntervals(sensor, filteredIntervals, sFrom, sTo)
		for i := range groups {
			groups[i].regions = sensorRegions
		}
		if windowEmpty {
			for i := range groups {
				groups[i].slices = nil
			}
		}
		if len(groups) == 1 && len(sensorRegions) == 0 && !denied {
			planned = append(planned, groups[0])
			continue
		}
		var nonEmpty []seriesPlan
		for _, g := range groups {
			validCount, err := s.countValidSlices(ctx, g.sensor.SensorID, g.slices, sensorRegions, maxPoints+1)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "count valid readings for sensor %d: %v", g.sensor.SensorID, err)
			}
			excluded, err := s.countInvalidSlices(ctx, g.sensor.SensorID, g.slices, sensorRegions)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "count invalid readings for sensor %d: %v", g.sensor.SensorID, err)
			}
			g.validCount = validCount
			g.hasValid = true
			g.excluded = excluded
			g.hasExcluded = true
			if validCount > 0 || excluded > 0 {
				nonEmpty = append(nonEmpty, g)
			}
		}
		if len(nonEmpty) == 0 {
			if len(regionIDs) > 0 || isLocation {
				continue
			}
			zeroType := sensor.SensorType
			zeroUnit := seriesUnit(sensor.SensorType, sensor.Unit)
			if len(allowedTypes) > 0 && len(groups) > 0 {
				zeroType = groups[0].sensorType
				zeroUnit = groups[0].unit
			}
			planned = append(planned, seriesPlan{
				sensor:     sensor,
				sensorType: zeroType,
				unit:       zeroUnit,
				firstFrom:  sFrom,
				regions:    sensorRegions,
			})
		} else {
			planned = append(planned, nonEmpty...)
		}
	}

	if isPaged {
		sortSeriesPlans(planned)
	}

	if !isPaged && !isAverage && len(planned) > maxSeries {
		return nil, status.Errorf(codes.InvalidArgument, "too many series: %d exceeds limit %d", len(planned), maxSeries)
	}

	var placementInferred bool
	if len(regions) > 0 && len(planned) > 0 {
		var allSlices []sensorTimeSlice
		for _, p := range planned {
			if _, isLoc := scopedLocationSensors[p.sensor.SensorID]; isLoc {
				continue
			}
			for _, sl := range p.slices {
				allSlices = append(allSlices, sensorTimeSlice{
					SensorID: p.sensor.SensorID,
					From:     sl.From,
					To:       sl.To,
				})
			}
		}
		placementInferred, err = s.repo.HasInferredMatch(ctx, allSlices, regions)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "check inferred placement: %v", err)
		}
	}

	var width time.Duration
	var bounds []time.Time
	if req.WholePeriod {
		bounds = []time.Time{from, to}
	} else if hasRequestedWidth {
		width = requestedWidth
		bounds = bucketBounds(from, to, width, loc)
	} else if isAverage {
		// GROUPING_AVERAGE is always bucketed, never raw.
		chosen, ok := chooseWidth(from, to, maxPoints, loc)
		if !ok {
			return nil, status.Errorf(codes.InvalidArgument, "no bucket width fits range within max_points %d", maxPoints)
		}
		width = chosen
		bounds = bucketBounds(from, to, width, loc)
	} else {
		needsBucketing := false
		for i := range planned {
			p := &planned[i]
			if len(p.slices) == 0 {
				continue
			}
			if !p.hasValid {
				count, err := s.countValidSlices(ctx, p.sensor.SensorID, p.slices, p.regions, maxPoints+1)
				if err != nil {
					return nil, status.Errorf(codes.Internal, "count valid readings for sensor %d: %v", p.sensor.SensorID, err)
				}
				p.validCount = count
				p.hasValid = true
			}
			if p.validCount > maxPoints {
				needsBucketing = true
				break
			}
		}
		if needsBucketing {
			chosen, ok := chooseWidth(from, to, maxPoints, loc)
			if !ok {
				return nil, status.Errorf(codes.InvalidArgument, "no bucket width fits range within max_points %d", maxPoints)
			}
			width = chosen
			bounds = bucketBounds(from, to, width, loc)
		}
	}

	gapThreshold := minGap
	if width > gapThreshold {
		gapThreshold = width
	}
	gapThresholdPB := durationpb.New(gapThreshold)

	resp := &pb.QueryReadingsResponse{
		Series:            make([]*pb.ReadingSeries, 0, len(planned)),
		From:              timestamppb.New(from),
		To:                timestamppb.New(to),
		TimeZone:          tzName,
		PlacementInferred: placementInferred,
		SharedLeftOut:     sharedLeftOut,
	}
	responseOwners := map[int64]VisibleBoard{}
	if width > 0 {
		resp.BucketWidth = durationpb.New(width)
	}

	var totalExcluded uint32
	usedLocationOwners := map[string]bool{}
	if isAverage {
		groups := groupPlansForAverage(planned)
		resp.Series = make([]*pb.ReadingSeries, 0, len(groups))
		for _, g := range groups {
			var groupExcluded uint32
			groupOwners := map[int64]VisibleBoard{}
			groupOwnerLevels := map[string]string{}
			byBucket := make(map[int]*avgBucketAcc)
			for _, p := range g.plans {
				board := scopedBoards[p.sensor.BoardID]
				ownerName, ownerLevel := seriesOwnerFor(p.sensor, scopedBoards, scopedLocationSensors)
				if _, isLoc := scopedLocationSensors[p.sensor.SensorID]; isLoc {
					usedLocationOwners[ownerName] = true
				} else {
					groupOwners[p.sensor.BoardID] = board
				}
				groupOwnerLevels[ownerName] = ownerLevel
				excluded := p.excluded
				if !p.hasExcluded && len(p.slices) > 0 {
					var err error
					excluded, err = s.countInvalidSlices(ctx, p.sensor.SensorID, p.slices, p.regions)
					if err != nil {
						return nil, status.Errorf(codes.Internal, "count invalid readings for sensor %d: %v", p.sensor.SensorID, err)
					}
				}
				groupExcluded += excluded

				if len(p.slices) == 0 {
					continue
				}
				buckets, err := s.bucketSlices(ctx, p.sensor.SensorID, p.slices, p.regions, bounds)
				if err != nil {
					return nil, status.Errorf(codes.Internal, "bucket readings for sensor %d: %v", p.sensor.SensorID, err)
				}
				for _, b := range buckets {
					acc, ok := byBucket[b.Index]
					if !ok {
						byBucket[b.Index] = &avgBucketAcc{
							index:               b.Index,
							sumOfMeans:          b.Avg,
							sensorCount:         1,
							totalCount:          b.Count,
							min:                 b.Min,
							minTime:             b.MinTime,
							minSensorID:         p.sensor.SensorID,
							minSensorLabel:      p.sensor.Name,
							minOwnerDisplayName: ownerName,
							max:                 b.Max,
							maxTime:             b.MaxTime,
							maxSensorID:         p.sensor.SensorID,
							maxSensorLabel:      p.sensor.Name,
							maxOwnerDisplayName: ownerName,
						}
						continue
					}
					acc.sumOfMeans += b.Avg
					acc.sensorCount++
					acc.totalCount += b.Count
					if b.Min < acc.min || (b.Min == acc.min && isEarlierExtreme(b.MinTime, acc.minTime, p.sensor.SensorID, acc.minSensorID)) {
						acc.min = b.Min
						acc.minTime = b.MinTime
						acc.minSensorID = p.sensor.SensorID
						acc.minSensorLabel = p.sensor.Name
						acc.minOwnerDisplayName = ownerName
					}
					if b.Max > acc.max || (b.Max == acc.max && isEarlierExtreme(b.MaxTime, acc.maxTime, p.sensor.SensorID, acc.maxSensorID)) {
						acc.max = b.Max
						acc.maxTime = b.MaxTime
						acc.maxSensorID = p.sensor.SensorID
						acc.maxSensorLabel = p.sensor.Name
						acc.maxOwnerDisplayName = ownerName
					}
				}
			}
			totalExcluded += groupExcluded

			if len(byBucket) == 0 {
				continue
			}
			for id, b := range groupOwners {
				responseOwners[id] = b
			}

			accs := make([]*avgBucketAcc, 0, len(byBucket))
			for _, acc := range byBucket {
				accs = append(accs, acc)
			}
			sort.Slice(accs, func(i, j int) bool { return accs[i].index < accs[j].index })

			series := &pb.ReadingSeries{
				Label:                fmt.Sprintf("%s average (%s)", g.key.sensorType, g.key.unit),
				SensorId:             0,
				BoardId:              0,
				SensorType:           g.key.sensorType,
				Unit:                 g.key.unit,
				GapThreshold:         gapThresholdPB,
				ExcludedInvalidCount: groupExcluded,
				Points:               make([]*pb.SeriesPoint, 0, len(accs)),
			}
			if len(groupOwnerLevels) == 1 {
				for name, level := range groupOwnerLevels {
					series.OwnerDisplayName = name
					series.AccessLevel = level
				}
			}
			var prevTime time.Time
			var prevBucketLen time.Duration
			for i, acc := range accs {
				ptTime := bounds[acc.index]
				if ptTime.Before(from) {
					ptTime = from
				}
				actualLen := bounds[acc.index+1].Sub(bounds[acc.index])
				gap := !req.WholePeriod && i > 0 && gapBefore(prevTime, ptTime, prevBucketLen)
				prevTime = ptTime
				prevBucketLen = actualLen
				sp := &pb.SeriesPoint{
					Time:                timestamppb.New(ptTime),
					Average:             acc.sumOfMeans / float64(acc.sensorCount),
					Min:                 acc.min,
					Max:                 acc.max,
					Count:               acc.totalCount,
					GapBefore:           gap,
					SensorCount:         acc.sensorCount,
					MinSensorId:         acc.minSensorID,
					MinSensorLabel:      acc.minSensorLabel,
					MinOwnerDisplayName: acc.minOwnerDisplayName,
					MaxSensorId:         acc.maxSensorID,
					MaxSensorLabel:      acc.maxSensorLabel,
					MaxOwnerDisplayName: acc.maxOwnerDisplayName,
				}
				if !acc.minTime.IsZero() {
					sp.MinTime = timestamppb.New(acc.minTime)
				}
				if !acc.maxTime.IsZero() {
					sp.MaxTime = timestamppb.New(acc.maxTime)
				}
				series.Points = append(series.Points, sp)
			}
			resp.Series = append(resp.Series, series)
		}
		resp.KeptApart = len(resp.Series) > 1
		resp.TotalSeriesCount = uint32(len(resp.Series))
	} else {
		pagePlanned := planned
		resp.TotalSeriesCount = uint32(len(planned))
		if isPaged {
			effectivePageSize := int(req.PageSize)
			if effectivePageSize > maxSeries {
				effectivePageSize = maxSeries
			}
			fp := pageWindowFingerprint(from, to, width, req.WholePeriod)
			offset := 0
			if req.PageToken != "" {
				offset, err = decodeSeriesPageToken(req.PageToken, fp)
				if err != nil {
					return nil, status.Error(codes.InvalidArgument, err.Error())
				}
			}
			if offset >= len(planned) {
				pagePlanned = nil
			} else {
				end := offset + effectivePageSize
				if end > len(planned) {
					end = len(planned)
				}
				pagePlanned = planned[offset:end]
				if end < len(planned) {
					resp.NextPageToken = encodeSeriesPageToken(end, fp)
				}
			}
		}

		var locSlices []seriesLocationSlice
		if !req.OmitLocationPaths {
			for i, p := range pagePlanned {
				for _, sl := range p.slices {
					locSlices = append(locSlices, seriesLocationSlice{
						SeriesIdx: i,
						SensorID:  p.sensor.SensorID,
						From:      sl.From,
						To:        sl.To,
					})
				}
			}
		}
		locRegionsByIdx := map[int][]int64{}
		if len(locSlices) > 0 {
			var boardSlices []seriesLocationSlice
			for _, sl := range locSlices {
				if _, ok := scopedLocationSensors[sl.SensorID]; !ok {
					boardSlices = append(boardSlices, sl)
				}
			}
			if len(boardSlices) > 0 {
				res, err := s.repo.QuerySeriesLocationPaths(ctx, boardSlices, regions, from, to)
				if err != nil {
					return nil, status.Errorf(codes.Internal, "query series location paths: %v", err)
				}
				for idx, ids := range res {
					locRegionsByIdx[idx] = ids
				}
			}
			for idx, p := range pagePlanned {
				if _, ok := scopedLocationSensors[p.sensor.SensorID]; !ok {
					continue
				}
				var sensorSlices []seriesLocationSlice
				for _, sl := range locSlices {
					if sl.SeriesIdx == idx {
						sensorSlices = append(sensorSlices, sl)
					}
				}
				if len(sensorSlices) == 0 {
					continue
				}
				res, err := s.repo.QuerySeriesLocationPaths(ctx, sensorSlices, p.regions, from, to)
				if err != nil {
					return nil, status.Errorf(codes.Internal, "query location sensor location paths: %v", err)
				}
				for k, ids := range res {
					locRegionsByIdx[k] = ids
				}
			}
		}
		locPathsByIdx := ownedLocationPaths(locRegionsByIdx, ownedRegions)

		var prefetched [][]bucketAgg
		if len(bounds) > 0 {
			prefetched, err = s.bucketSeries(ctx, pagePlanned, regions, bounds)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "%v", err)
			}
		}

		resp.Series = make([]*pb.ReadingSeries, 0, len(pagePlanned))
		for i, p := range pagePlanned {
			excluded := p.excluded
			if !p.hasExcluded && len(p.slices) > 0 {
				var err error
				excluded, err = s.countInvalidSlices(ctx, p.sensor.SensorID, p.slices, p.regions)
				if err != nil {
					return nil, status.Errorf(codes.Internal, "count invalid readings for sensor %d: %v", p.sensor.SensorID, err)
				}
			}
			totalExcluded += excluded

			ownerName, ownerLevel := seriesOwnerFor(p.sensor, scopedBoards, scopedLocationSensors)
			if _, isLoc := scopedLocationSensors[p.sensor.SensorID]; isLoc {
				usedLocationOwners[ownerName] = true
			} else {
				responseOwners[p.sensor.BoardID] = scopedBoards[p.sensor.BoardID]
			}
			series := &pb.ReadingSeries{
				Label:                p.sensor.Name,
				SensorId:             p.sensor.SensorID,
				BoardId:              p.sensor.BoardID,
				SensorType:           p.sensorType,
				Unit:                 p.unit,
				GapThreshold:         gapThresholdPB,
				ExcludedInvalidCount: excluded,
				SensorName:           p.sensor.Name,
				BoardName:            p.sensor.BoardName,
				LocationPaths:        locPathsByIdx[i],
				OwnerDisplayName:     ownerName,
				AccessLevel:          ownerLevel,
			}

			if len(p.slices) == 0 {
				resp.Series = append(resp.Series, series)
				continue
			}

			if len(bounds) == 0 {
				raw, err := s.rawSlices(ctx, p.sensor.SensorID, p.slices, p.regions)
				if err != nil {
					return nil, status.Errorf(codes.Internal, "raw readings for sensor %d: %v", p.sensor.SensorID, err)
				}
				series.Points = make([]*pb.SeriesPoint, 0, len(raw))
				var prevTime time.Time
				for i, pt := range raw {
					gap := i > 0 && gapBefore(prevTime, pt.RecordedAt, 0)
					prevTime = pt.RecordedAt
					series.Points = append(series.Points, &pb.SeriesPoint{
						Time:                timestamppb.New(pt.RecordedAt),
						Average:             pt.Value,
						Min:                 pt.Value,
						Max:                 pt.Value,
						Count:               1,
						GapBefore:           gap,
						SensorCount:         1,
						MinOwnerDisplayName: ownerName,
						MaxOwnerDisplayName: ownerName,
					})
				}
			} else {
				buckets := prefetched[i]
				series.Points = make([]*pb.SeriesPoint, 0, len(buckets))
				var prevTime time.Time
				var prevBucketLen time.Duration
				for i, b := range buckets {
					ptTime := bounds[b.Index]
					if ptTime.Before(from) {
						ptTime = from
					}
					actualLen := bounds[b.Index+1].Sub(bounds[b.Index])
					gap := !req.WholePeriod && i > 0 && gapBefore(prevTime, ptTime, prevBucketLen)
					prevTime = ptTime
					prevBucketLen = actualLen
					sp := &pb.SeriesPoint{
						Time:                timestamppb.New(ptTime),
						Average:             b.Avg,
						Min:                 b.Min,
						Max:                 b.Max,
						Count:               b.Count,
						GapBefore:           gap,
						SensorCount:         1,
						MinSensorId:         p.sensor.SensorID,
						MinSensorLabel:      p.sensor.Name,
						MinOwnerDisplayName: ownerName,
						MaxSensorId:         p.sensor.SensorID,
						MaxSensorLabel:      p.sensor.Name,
						MaxOwnerDisplayName: ownerName,
					}
					if !b.MinTime.IsZero() {
						sp.MinTime = timestamppb.New(b.MinTime)
					}
					if !b.MaxTime.IsZero() {
						sp.MaxTime = timestamppb.New(b.MaxTime)
					}
					series.Points = append(series.Points, sp)
				}
			}

			resp.Series = append(resp.Series, series)
		}
	}
	resp.ExcludedInvalidCount = totalExcluded
	resp.Owners = appendLocationOwners(contentOwnersForBoards(responseOwners), usedLocationOwners)

	supportReq, supportActive, err := s.resolveSupportRead(ctx, readerID)
	if err != nil {
		return nil, err
	}
	if supportActive {
		views := make([]supportView, 0, len(resp.Series)*2)
		seenBoards := map[int64]bool{}
		for _, series := range resp.Series {
			if series.BoardId != 0 && !seenBoards[series.BoardId] {
				seenBoards[series.BoardId] = true
				name := series.BoardName
				if name == "" {
					name = visibleBoards[series.BoardId].DeviceID
				}
				views = append(views, supportView{Kind: SupportViewBoard, ItemID: series.BoardId, Name: name})
			}
			if series.SensorId != 0 {
				views = append(views, s.supportSensorView(ctx, series.SensorId, series.SensorName))
			}
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}

	s.logger.Info("readings queried",
		"sensor_count", len(sensors),
		"series_count", len(resp.Series),
		"from", from,
		"to", to,
		"time_zone", tzName,
		"bucket_width", width,
		"grouping", req.Grouping,
		"whole_period", req.WholePeriod,
		"kept_apart", resp.KeptApart,
		"excluded_invalid", totalExcluded,
		"placement_inferred", placementInferred,
	)
	return resp, nil
}
