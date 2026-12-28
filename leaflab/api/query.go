package main

import (
	"context"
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
	CountValidReadings(ctx context.Context, sensorID int64, from, to time.Time, limit int) (int, error)
	CountInvalidReadings(ctx context.Context, sensorID int64, from, to time.Time) (uint32, error)
	RawReadings(ctx context.Context, sensorID int64, from, to time.Time) ([]ReadingPoint, error)
	BucketReadings(ctx context.Context, sensorID int64, from, to time.Time, bounds []time.Time) ([]bucketAgg, error)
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

	var width time.Duration
	if hasRequestedWidth {
		width = requestedWidth
	} else {
		needsBucketing := false
		for _, sensor := range sensors {
			count, err := s.repo.CountValidReadings(ctx, sensor.SensorID, from, to, maxPoints+1)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "count valid readings for sensor %d: %v", sensor.SensorID, err)
			}
			if count > maxPoints {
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
		Series:   make([]*pb.ReadingSeries, 0, len(sensors)),
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		TimeZone: tzName,
	}
	if width > 0 {
		resp.BucketWidth = durationpb.New(width)
	}

	var totalExcluded uint32
	for _, sensor := range sensors {
		excluded, err := s.repo.CountInvalidReadings(ctx, sensor.SensorID, from, to)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "count invalid readings for sensor %d: %v", sensor.SensorID, err)
		}
		totalExcluded += excluded

		series := &pb.ReadingSeries{
			Label:                sensor.Name,
			SensorId:             sensor.SensorID,
			BoardId:              sensor.BoardID,
			SensorType:           sensor.SensorType,
			Unit:                 sensor.Unit,
			GapThreshold:         gapThresholdPB,
			ExcludedInvalidCount: excluded,
		}

		if width == 0 {
			raw, err := s.repo.RawReadings(ctx, sensor.SensorID, from, to)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "raw readings for sensor %d: %v", sensor.SensorID, err)
			}
			series.Points = make([]*pb.SeriesPoint, 0, len(raw))
			var prevTime time.Time
			for i, p := range raw {
				gap := i > 0 && gapBefore(prevTime, p.RecordedAt, 0)
				prevTime = p.RecordedAt
				series.Points = append(series.Points, &pb.SeriesPoint{
					Time:      timestamppb.New(p.RecordedAt),
					Average:   p.Value,
					Min:       p.Value,
					Max:       p.Value,
					Count:     1,
					GapBefore: gap,
				})
			}
		} else {
			buckets, err := s.repo.BucketReadings(ctx, sensor.SensorID, from, to, bounds)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "bucket readings for sensor %d: %v", sensor.SensorID, err)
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
		"from", from,
		"to", to,
		"time_zone", tzName,
		"bucket_width", width,
		"excluded_invalid", totalExcluded,
	)
	return resp, nil
}
