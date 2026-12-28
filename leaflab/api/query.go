package main

import (
	"context"
	"math"
	"sort"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// readingQueryStore is the subset of *Repository methods QueryReadings uses.
type readingQueryStore interface {
	QuerySensors(ctx context.Context, sensorIDs []int64) ([]querySensor, error)
	QueryMeasureIntervals(ctx context.Context, sensorIDs []int64, from, to time.Time) ([]measureInterval, error)
	CountValidReadings(ctx context.Context, sensorID int64, from, to time.Time, limit int) (int, error)
	CountInvalidReadings(ctx context.Context, sensorID int64, from, to time.Time) (uint32, error)
	RawReadings(ctx context.Context, sensorID int64, from, to time.Time) ([]ReadingPoint, error)
	BucketReadings(ctx context.Context, sensorID int64, from, to time.Time, bounds []time.Time) ([]bucketAgg, error)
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

func (s *LeafLabAPIServer) countValidSlices(ctx context.Context, sensorID int64, slices []timeRange, limit int) (int, error) {
	total := 0
	for _, sl := range slices {
		remaining := limit - total
		if remaining <= 0 {
			return limit, nil
		}
		c, err := s.repo.CountValidReadings(ctx, sensorID, sl.From, sl.To, remaining)
		if err != nil {
			return 0, err
		}
		total += c
	}
	return total, nil
}

func (s *LeafLabAPIServer) countInvalidSlices(ctx context.Context, sensorID int64, slices []timeRange) (uint32, error) {
	var total uint32
	for _, sl := range slices {
		c, err := s.repo.CountInvalidReadings(ctx, sensorID, sl.From, sl.To)
		if err != nil {
			return 0, err
		}
		total += c
	}
	return total, nil
}

func (s *LeafLabAPIServer) rawSlices(ctx context.Context, sensorID int64, slices []timeRange) ([]ReadingPoint, error) {
	var out []ReadingPoint
	for _, sl := range slices {
		pts, err := s.repo.RawReadings(ctx, sensorID, sl.From, sl.To)
		if err != nil {
			return nil, err
		}
		out = append(out, pts...)
	}
	return out, nil
}

func (s *LeafLabAPIServer) bucketSlices(ctx context.Context, sensorID int64, slices []timeRange, bounds []time.Time) ([]bucketAgg, error) {
	if len(slices) == 1 {
		return s.repo.BucketReadings(ctx, sensorID, slices[0].From, slices[0].To, bounds)
	}
	merged := make(map[int]bucketAgg)
	for _, sl := range slices {
		buckets, err := s.repo.BucketReadings(ctx, sensorID, sl.From, sl.To, bounds)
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
			cur.Min = math.Min(cur.Min, b.Min)
			cur.Max = math.Max(cur.Max, b.Max)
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

// rejectUnsupportedM8bFields refuses M8b request fields that are defined in
// the proto contract but not yet implemented, so callers never get silent
// no-ops.
func rejectUnsupportedM8bFields(req *pb.QueryReadingsRequest) error {
	if req.Filter != nil && len(req.Filter.RegionIds) > 0 {
		return status.Error(codes.InvalidArgument, "filter.region_ids is not yet supported")
	}
	if req.Filter != nil && len(req.Filter.BoardIds) > 0 {
		return status.Error(codes.InvalidArgument, "filter.board_ids is not yet supported")
	}
	if req.Filter != nil && len(req.Filter.SensorTypes) > 0 {
		return status.Error(codes.InvalidArgument, "filter.sensor_types is not yet supported")
	}
	if req.Grouping == pb.Grouping_GROUPING_AVERAGE {
		return status.Error(codes.InvalidArgument, "grouping GROUPING_AVERAGE is not yet supported")
	}
	if req.WholePeriod {
		return status.Error(codes.InvalidArgument, "whole_period is not yet supported")
	}
	if req.Period != pb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED {
		return status.Error(codes.InvalidArgument, "period is not yet supported")
	}
	return nil
}

// QueryReadings returns labelled reading series for one or more sensors over
// [from, to), either raw or bucketed at a single shared width.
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
	if err := rejectUnsupportedM8bFields(req); err != nil {
		return nil, err
	}

	if req.From == nil || req.To == nil {
		return nil, status.Error(codes.InvalidArgument, "from and to are required")
	}
	if err := req.From.CheckValid(); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid from timestamp: %v", err)
	}
	if err := req.To.CheckValid(); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid to timestamp: %v", err)
	}
	from := req.From.AsTime()
	to := req.To.AsTime()
	if !to.After(from) {
		return nil, status.Error(codes.InvalidArgument, "to must be after from")
	}

	if req.Filter == nil || len(req.Filter.SensorIds) == 0 {
		return nil, status.Error(codes.InvalidArgument, "filter.sensor_ids must not be empty")
	}
	sensorIDs := dedupeSortedIDs(req.Filter.SensorIds)
	if len(sensorIDs) > maxSeries {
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
		tzName = "UTC"
	}
	loc, err := loadZone(req.TimeZone)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	var requestedWidth time.Duration
	hasRequestedWidth := req.BucketWidth != nil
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

	sensors, err := s.repo.QuerySensors(ctx, sensorIDs)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "query sensors: %v", err)
	}
	found := make(map[int64]struct{}, len(sensors))
	for _, sensor := range sensors {
		found[sensor.SensorID] = struct{}{}
	}
	for _, id := range sensorIDs {
		if _, ok := found[id]; !ok {
			return nil, status.Errorf(codes.NotFound, "sensor %d not found", id)
		}
	}
	sort.Slice(sensors, func(i, j int) bool { return sensors[i].SensorID < sensors[j].SensorID })

	intervals, err := s.repo.QueryMeasureIntervals(ctx, sensorIDs, from, to)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "query measure intervals: %v", err)
	}
	intervalsBySensor := make(map[int64][]measureInterval, len(sensors))
	for _, iv := range intervals {
		intervalsBySensor[iv.SensorID] = append(intervalsBySensor[iv.SensorID], iv)
	}

	var planned []seriesPlan
	for _, sensor := range sensors {
		groups := groupSensorIntervals(sensor, intervalsBySensor[sensor.SensorID], from, to)
		if len(groups) == 1 {
			planned = append(planned, groups[0])
			continue
		}
		var nonEmpty []seriesPlan
		for _, g := range groups {
			validCount, err := s.countValidSlices(ctx, g.sensor.SensorID, g.slices, maxPoints+1)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "count valid readings for sensor %d: %v", g.sensor.SensorID, err)
			}
			excluded, err := s.countInvalidSlices(ctx, g.sensor.SensorID, g.slices)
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
			planned = append(planned, seriesPlan{
				sensor:     sensor,
				sensorType: sensor.SensorType,
				unit:       seriesUnit(sensor.SensorType, sensor.Unit),
				firstFrom:  from,
			})
		} else {
			planned = append(planned, nonEmpty...)
		}
	}

	if len(planned) > maxSeries {
		return nil, status.Errorf(codes.InvalidArgument, "too many series: %d exceeds limit %d", len(planned), maxSeries)
	}

	var width time.Duration
	if hasRequestedWidth {
		width = requestedWidth
	} else {
		needsBucketing := false
		for i := range planned {
			p := &planned[i]
			if len(p.slices) == 0 {
				continue
			}
			if !p.hasValid {
				count, err := s.countValidSlices(ctx, p.sensor.SensorID, p.slices, maxPoints+1)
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
		}
	}

	gapThreshold := minGap
	if width > gapThreshold {
		gapThreshold = width
	}
	gapThresholdPB := durationpb.New(gapThreshold)

	var bounds []time.Time
	if width > 0 {
		bounds = bucketBounds(from, to, width, loc)
	}

	resp := &pb.QueryReadingsResponse{
		Series:   make([]*pb.ReadingSeries, 0, len(planned)),
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		TimeZone: tzName,
	}
	if width > 0 {
		resp.BucketWidth = durationpb.New(width)
	}

	var totalExcluded uint32
	for _, p := range planned {
		excluded := p.excluded
		if !p.hasExcluded && len(p.slices) > 0 {
			var err error
			excluded, err = s.countInvalidSlices(ctx, p.sensor.SensorID, p.slices)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "count invalid readings for sensor %d: %v", p.sensor.SensorID, err)
			}
		}
		totalExcluded += excluded

		series := &pb.ReadingSeries{
			Label:                p.sensor.Name,
			SensorId:             p.sensor.SensorID,
			BoardId:              p.sensor.BoardID,
			SensorType:           p.sensorType,
			Unit:                 p.unit,
			GapThreshold:         gapThresholdPB,
			ExcludedInvalidCount: excluded,
		}

		if len(p.slices) == 0 {
			resp.Series = append(resp.Series, series)
			continue
		}

		if width == 0 {
			raw, err := s.rawSlices(ctx, p.sensor.SensorID, p.slices)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "raw readings for sensor %d: %v", p.sensor.SensorID, err)
			}
			series.Points = make([]*pb.SeriesPoint, 0, len(raw))
			var prevTime time.Time
			for i, pt := range raw {
				gap := i > 0 && gapBefore(prevTime, pt.RecordedAt, 0)
				prevTime = pt.RecordedAt
				series.Points = append(series.Points, &pb.SeriesPoint{
					Time:      timestamppb.New(pt.RecordedAt),
					Average:   pt.Value,
					Min:       pt.Value,
					Max:       pt.Value,
					Count:     1,
					GapBefore: gap,
				})
			}
		} else {
			buckets, err := s.bucketSlices(ctx, p.sensor.SensorID, p.slices, bounds)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "bucket readings for sensor %d: %v", p.sensor.SensorID, err)
			}
			series.Points = make([]*pb.SeriesPoint, 0, len(buckets))
			var prevTime time.Time
			var prevBucketLen time.Duration
			for i, b := range buckets {
				ptTime := bounds[b.Index]
				if ptTime.Before(from) {
					ptTime = from
				}
				actualLen := bounds[b.Index+1].Sub(bounds[b.Index])
				gap := i > 0 && gapBefore(prevTime, ptTime, prevBucketLen)
				prevTime = ptTime
				prevBucketLen = actualLen
				series.Points = append(series.Points, &pb.SeriesPoint{
					Time:      timestamppb.New(ptTime),
					Average:   b.Avg,
					Min:       b.Min,
					Max:       b.Max,
					Count:     b.Count,
					GapBefore: gap,
				})
			}
		}

		resp.Series = append(resp.Series, series)
	}
	resp.ExcludedInvalidCount = totalExcluded

	s.logger.Info("readings queried",
		"sensor_count", len(sensors),
		"series_count", len(resp.Series),
		"from", from,
		"to", to,
		"time_zone", tzName,
		"bucket_width", width,
		"excluded_invalid", totalExcluded,
	)
	return resp, nil
}
