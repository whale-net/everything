package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// TimelineSpan is the time from From until To; a nil To is still running.
type TimelineSpan struct {
	From time.Time
	To   *time.Time
}

func (s TimelineSpan) covers(t time.Time) bool {
	return !t.Before(s.From) && (s.To == nil || t.Before(*s.To))
}

// TimelineValue is what one of a sensor's properties was over a span.
type TimelineValue[T any] struct {
	TimelineSpan
	Value T
}

// TimelineWiring is where a sensor was wired.
type TimelineWiring struct {
	I2CAddress *uint32 // nil when not recorded
	MuxPath    []*configpb.MuxHop
}

func (w TimelineWiring) equal(o TimelineWiring) bool {
	sameAddress := (w.I2CAddress == nil) == (o.I2CAddress == nil) &&
		(w.I2CAddress == nil || *w.I2CAddress == *o.I2CAddress)
	return sameAddress && slices.EqualFunc(w.MuxPath, o.MuxPath, func(a, b *configpb.MuxHop) bool {
		return proto.Equal(a, b)
	})
}

// TimelineRegion is a region a sensor was placed in. Name is blank when the
// caller does not own the region.
type TimelineRegion struct {
	RegionID int64
	Name     string
}

// SensorHistory is what was recorded about one sensor. Each list is oldest first.
type SensorHistory struct {
	RegisteredAt time.Time
	Names        []TimelineValue[string]
	Wiring       []TimelineValue[TimelineWiring]
	Regions      []TimelineValue[TimelineRegion]
	// Gaps are the times it was retired or missing from the board's reports.
	Gaps []TimelineSpan
}

// limitSensorRegions narrows one sensor's recorded placement spans to a
// location grant's window (M17-05): only placements in the shared location or
// one of the owner's locations beneath it, overlapping [From, To) and clipped
// to it, are kept. A nil or unlimited limit returns the spans unchanged.
func limitSensorRegions(regions []TimelineValue[TimelineRegion], limit *ReadingLimit) []TimelineValue[TimelineRegion] {
	if !limit.Limited() {
		return regions
	}
	var allowed map[int64]bool
	if len(limit.RegionIDs) > 0 {
		allowed = make(map[int64]bool, len(limit.RegionIDs))
		for _, id := range limit.RegionIDs {
			allowed[id] = true
		}
	}
	out := make([]TimelineValue[TimelineRegion], 0, len(regions))
	for _, span := range regions {
		if allowed != nil && !allowed[span.Value.RegionID] {
			continue
		}
		if !limit.From.IsZero() && span.From.Before(limit.From) {
			span.From = limit.From
		}
		if limit.To != nil && span.To != nil && span.To.After(*limit.To) {
			clipped := *limit.To
			span.To = &clipped
		} else if limit.To != nil && span.To == nil && span.From.After(*limit.To) {
			continue
		}
		if span.To != nil && !span.To.After(span.From) {
			continue
		}
		if limit.To != nil && !span.From.Before(*limit.To) {
			continue
		}
		out = append(out, span)
	}
	return out
}

// TimelinePeriod is a stretch of unchanged name, wiring and region.
type TimelinePeriod struct {
	TimelineSpan
	Name   string
	Wiring TimelineWiring
	Region string
}

// Changes closer together than this were one change written in several steps.
const timelineWriteSkew = time.Second

// DeriveSensorTimeline splits a sensor's life, from registration until end
// (nil while still running), wherever its name, wiring or region changed,
// leaving the gaps out. current supplies the name and wiring of a sensor with
// none recorded.
func DeriveSensorTimeline(h SensorHistory, current TimelinePeriod, end *time.Time) []TimelinePeriod {
	start := h.RegisteredAt
	if end != nil && !end.After(start) {
		return nil
	}
	inRange := func(t time.Time) bool { return t.After(start) && (end == nil || t.Before(*end)) }

	bounds := []time.Time{start}
	add := func(s TimelineSpan) {
		if inRange(s.From) {
			bounds = append(bounds, s.From)
		}
		if s.To != nil && inRange(*s.To) {
			bounds = append(bounds, *s.To)
		}
	}
	for _, v := range h.Names {
		add(v.TimelineSpan)
	}
	for _, v := range h.Wiring {
		add(v.TimelineSpan)
	}
	for _, v := range h.Regions {
		add(v.TimelineSpan)
	}
	for _, g := range h.Gaps {
		add(g)
	}
	slices.SortFunc(bounds, time.Time.Compare)

	// Each boundary runs from the first to the last of a cluster of writes.
	type boundary struct{ first, last time.Time }
	clusters := []boundary{{bounds[0], bounds[0]}}
	for _, t := range bounds[1:] {
		if c := &clusters[len(clusters)-1]; t.Sub(c.last) < timelineWriteSkew {
			c.last = t
		} else {
			clusters = append(clusters, boundary{t, t})
		}
	}

	var out []TimelinePeriod
	for i, c := range clusters {
		to := end
		if i+1 < len(clusters) {
			next := clusters[i+1].first
			to = &next
		}
		at := c.last
		if slices.ContainsFunc(h.Gaps, func(g TimelineSpan) bool { return g.covers(at) }) {
			continue
		}
		p := TimelinePeriod{
			TimelineSpan: TimelineSpan{From: c.first, To: to},
			Name:         latestValue(h.Names, at, current.Name),
			Wiring:       latestValue(h.Wiring, at, current.Wiring),
		}
		for _, r := range h.Regions {
			if r.covers(at) {
				p.Region = r.Value.Name
			}
		}
		if n := len(out); n > 0 && out[n-1].To != nil && out[n-1].To.Equal(p.From) &&
			out[n-1].Name == p.Name && out[n-1].Region == p.Region && out[n-1].Wiring.equal(p.Wiring) {
			out[n-1].To = p.To
			continue
		}
		out = append(out, p)
	}
	return out
}

// latestValue is the last value recorded by at. A name and wiring always exist,
// so the first one also covers the time before it was recorded.
func latestValue[T any](values []TimelineValue[T], at time.Time, none T) T {
	if len(values) == 0 {
		return none
	}
	out := values[0].Value
	for _, v := range values {
		if !v.From.After(at) {
			out = v.Value
		}
	}
	return out
}

// GetBoardSensorTimeline returns each sensor the caller can see on a board they
// own, with its periods. Everything before the caller's ownership is clamped
// away, and regions the caller does not own are shown without a name.
func (s *LeafLabAPIServer) GetBoardSensorTimeline(ctx context.Context, req *pb.GetBoardSensorTimelineRequest) (*pb.GetBoardSensorTimelineResponse, error) {
	v, err := s.visibleBoard(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	supportReq, supportActive, err := s.resolveSupportRead(ctx, readerID)
	if err != nil {
		return nil, err
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}
	ownedRegions, err := s.repo.ListVisibleRegions(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible regions: %v", err)
	}
	identity, err := s.repo.GetBoardIdentity(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}
	sensors, err := s.repo.ListSensorDetailsForBoard(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor details: %v", err)
	}
	history, err := s.repo.ListBoardSensorHistory(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor history: %v", err)
	}

	resp := &pb.GetBoardSensorTimelineResponse{
		DeviceId:         identity.DeviceID,
		BoardName:        boardNameOrEmpty(identity.BoardName),
		OwnerDisplayName: v.OwnerDisplayName,
		AccessLevel:      boardAccessLevelString(v),
	}
	for _, sensor := range sensors {
		if hidden[sensor.SensorID] {
			continue
		}
		regionName := sensor.RegionName
		if !v.OwnerViews() {
			regionName = ""
		} else if sensor.RegionID != nil {
			if _, ok := ownedRegions[*sensor.RegionID]; !ok {
				regionName = ""
			}
		}
		latest := historyWindowTime(v, sensor.LatestRecordedAt)
		row := &pb.SensorTimelineRow{
			SensorId:       sensor.SensorID,
			SensorName:     sensor.SensorName,
			SensorTypeName: sensor.SensorTypeName,
			Unit:           sensor.Unit,
			RegionName:     regionName,
			State:          SensorStateOf(sensor.Retired, sensor.MissingFromReport),
			LastHeard:      lastHeardProto(latest),
		}
		// An active sensor is still running; any other ends when last heard.
		var end *time.Time
		if row.State != pb.SensorState_SENSOR_STATE_ACTIVE {
			if latest == nil {
				resp.Sensors = append(resp.Sensors, row)
				continue
			}
			end = latest
		}
		h := history[sensor.SensorID]
		h.RegisteredAt = v.Clamp(h.RegisteredAt)
		current := TimelinePeriod{
			Name:   sensor.SensorName,
			Wiring: TimelineWiring{I2CAddress: sensor.I2CAddress, MuxPath: sensor.MuxPath},
		}
		if !v.OwnerViews() {
			// A friend sees sensor presence and names, never wiring or locations.
			h.Wiring = nil
			h.Regions = nil
			current.Wiring = TimelineWiring{}
		} else {
			kept := make([]TimelineValue[TimelineRegion], 0, len(h.Regions))
			for _, span := range h.Regions {
				r, ok := ownedRegions[span.Value.RegionID]
				if !ok {
					span.Value.Name = ""
					kept = append(kept, span)
					continue
				}
				if r.Shared && !r.HistoryFrom.IsZero() {
					kept = append(kept, limitSensorRegions([]TimelineValue[TimelineRegion]{span},
						&ReadingLimit{RegionIDs: []int64{r.RegionID}, From: r.HistoryFrom})...)
					continue
				}
				kept = append(kept, span)
			}
			h.Regions = kept
		}
		for _, p := range DeriveSensorTimeline(h, current, end) {
			out := &pb.SensorTimelinePeriod{
				SensorName: p.Name,
				I2CAddress: p.Wiring.I2CAddress,
				MuxPath:    p.Wiring.MuxPath,
				RegionName: p.Region,
				Start:      timestamppb.New(p.From),
			}
			if p.To != nil {
				out.End = timestamppb.New(*p.To)
			}
			row.Periods = append(row.Periods, out)
		}
		resp.Sensors = append(resp.Sensors, row)
	}
	if supportActive {
		views := make([]supportView, 0, 1+len(resp.Sensors))
		bv := supportView{Kind: SupportViewBoard, ItemID: req.BoardId, Name: boardNameOrEmpty(identity.BoardName)}
		if bv.Name == "" {
			bv.Name = identity.DeviceID
		}
		views = append(views, bv)
		for _, row := range resp.Sensors {
			views = append(views, supportView{Kind: SupportViewSensor, ItemID: row.SensorId, Name: row.SensorName})
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// ListBoardSensorHistory reads the name, wiring, region, retirement and
// report-absence history of every sensor on a board.
func (r *Repository) ListBoardSensorHistory(ctx context.Context, boardID int64) (map[int64]SensorHistory, error) {
	out := map[int64]SensorHistory{}
	// each runs a query over the board's sensors and hands every row to scan.
	each := func(what, query string, scan func(pgx.Rows) error) error {
		rows, err := r.db.Query(ctx, query, boardID)
		if err != nil {
			return fmt.Errorf("list %s on board %d: %w", what, boardID, err)
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows); err != nil {
				return fmt.Errorf("scan %s on board %d: %w", what, boardID, err)
			}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("list %s on board %d: %w", what, boardID, err)
		}
		return nil
	}

	var id int64
	var span TimelineSpan
	var text string

	if err := each("sensor registrations", `
		SELECT sensor_id, registered_at FROM sensor WHERE board_id = $1
	`, func(rows pgx.Rows) error {
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return err
		}
		out[id] = SensorHistory{RegisteredAt: at}
		return nil
	}); err != nil {
		return nil, err
	}

	// record appends to a sensor's history; one registered since the query
	// above is not listed.
	record := func(add func(*SensorHistory)) {
		if h, ok := out[id]; ok {
			add(&h)
			out[id] = h
		}
	}

	if err := each("sensor names", `
		SELECT h.sensor_id, h.valid_from, h.valid_to, h.name
		FROM sensor_name_history h
		JOIN sensor s ON s.sensor_id = h.sensor_id
		WHERE s.board_id = $1
		ORDER BY h.valid_from
	`, func(rows pgx.Rows) error {
		if err := rows.Scan(&id, &span.From, &span.To, &text); err != nil {
			return err
		}
		record(func(h *SensorHistory) { h.Names = append(h.Names, TimelineValue[string]{span, text}) })
		return nil
	}); err != nil {
		return nil, err
	}

	if err := each("sensor wiring", `
		SELECT h.sensor_id, h.valid_from, h.valid_to, h.i2c_address, h.mux_path
		FROM sensor_hw_history h
		JOIN sensor s ON s.sensor_id = h.sensor_id
		WHERE s.board_id = $1
		ORDER BY h.valid_from
	`, func(rows pgx.Rows) error {
		var address *int32
		var muxJSON json.RawMessage
		if err := rows.Scan(&id, &span.From, &span.To, &address, &muxJSON); err != nil {
			return err
		}
		var wiring TimelineWiring
		if address != nil {
			a := uint32(*address)
			wiring.I2CAddress = &a
		}
		var err error
		if wiring.MuxPath, err = parseMuxPath(muxJSON); err != nil {
			return fmt.Errorf("sensor %d: %w", id, err)
		}
		record(func(h *SensorHistory) { h.Wiring = append(h.Wiring, TimelineValue[TimelineWiring]{span, wiring}) })
		return nil
	}); err != nil {
		return nil, err
	}

	if err := each("sensor regions", `
		SELECT h.sensor_id, h.valid_from, h.valid_to, h.region_id, rg.name
		FROM sensor_region_history h
		JOIN sensor s ON s.sensor_id = h.sensor_id
		JOIN region rg ON rg.region_id = h.region_id
		WHERE s.board_id = $1
		ORDER BY h.valid_from
	`, func(rows pgx.Rows) error {
		var region TimelineRegion
		if err := rows.Scan(&id, &span.From, &span.To, &region.RegionID, &region.Name); err != nil {
			return err
		}
		record(func(h *SensorHistory) {
			h.Regions = append(h.Regions, TimelineValue[TimelineRegion]{span, region})
		})
		return nil
	}); err != nil {
		return nil, err
	}

	if err := each("sensor gaps", `
		SELECT h.sensor_id, h.valid_from, h.valid_to
		FROM (
			SELECT sensor_id, valid_from, valid_to FROM sensor_retirement_history
			UNION ALL
			SELECT sensor_id, valid_from, valid_to FROM sensor_report_absence_history
		) h
		JOIN sensor s ON s.sensor_id = h.sensor_id
		WHERE s.board_id = $1
		ORDER BY h.valid_from
	`, func(rows pgx.Rows) error {
		if err := rows.Scan(&id, &span.From, &span.To); err != nil {
			return err
		}
		record(func(h *SensorHistory) { h.Gaps = append(h.Gaps, span) })
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}
