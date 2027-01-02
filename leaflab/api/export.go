package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// maxConcurrentExports caps simultaneous ExportReadings streams per leaflab-api replica.
const (
	maxConcurrentExports = 2
	exportChunkSize      = 64 * 1024
	exportAuditTimeout   = 5 * time.Second
)

// ExportRow is one raw reading row emitted by ExportReadings in either CSV or Parquet.
// OwnerDisplayName carries only display_name — never email or oidc_sub.
type ExportRow struct {
	RecordedAt        time.Time
	Value             float64
	Unit              string
	SensorType        string
	SensorID          int64
	SensorName        string
	BoardID           int64
	BoardName         string
	LocationPath      string
	PlacementInferred bool
	OwnerDisplayName  string
	// AccessLevel is the caller's level on the board ("change" or "view").
	AccessLevel string
	IsInvalid   bool
}

type exportQueryParams struct {
	SensorIDs   []int64
	BoardIDs    []int64
	SensorTypes []string
	Regions     []regionInterval
	From        time.Time
	To          time.Time
	// VisibleBoards are the boards the export covers (owned, or shared
	// view-only); each contributes only readings from its history window start.
	VisibleBoards []VisibleBoard
	// HiddenSensorIDs are the caller's sensors retired before their ownership began.
	HiddenSensorIDs []int64
	// VisibleSensors are the sensors the caller reaches only through a
	// household location share (M17-05); each contributes only readings inside
	// its location window and their placement must be recorded there too.
	VisibleSensors []VisibleSensor
	// OwnedRegions supply location paths and owner names. Regions absent from
	// this set are reported as empty location columns.
	OwnedRegions []VisibleRegion
}

type exportStore interface {
	RecordExportAudit(ctx context.Context, entry ExportAuditEntry) error
	StreamExportReadings(ctx context.Context, params exportQueryParams, emit func(ExportRow) error) error
}

func (s *LeafLabAPIServer) exportSemaphore() chan struct{} {
	s.exportSemOnce.Do(func() {
		s.exportSem = make(chan struct{}, maxConcurrentExports)
	})
	return s.exportSem
}

func exportFormatName(f pb.ExportFormat) (string, bool) {
	switch f {
	case pb.ExportFormat_EXPORT_FORMAT_CSV:
		return "csv", true
	case pb.ExportFormat_EXPORT_FORMAT_PARQUET:
		return "parquet", true
	default:
		return "", false
	}
}

func marshalExportSelection(f *pb.ReadingFilter) json.RawMessage {
	if f == nil {
		return nil
	}
	payload := struct {
		SensorIDs   []int64  `json:"sensor_ids,omitempty"`
		RegionIDs   []int64  `json:"region_ids,omitempty"`
		BoardIDs    []int64  `json:"board_ids,omitempty"`
		SensorTypes []string `json:"sensor_types,omitempty"`
	}{
		SensorIDs:   dedupeSortedIDs(f.SensorIds),
		RegionIDs:   dedupeSortedIDs(f.RegionIds),
		BoardIDs:    dedupeSortedIDs(f.BoardIds),
		SensorTypes: dedupeSortedStrings(f.SensorTypes),
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return b
}

func (s *LeafLabAPIServer) recordExportAuditSafe(ctx context.Context, entry ExportAuditEntry) {
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), exportAuditTimeout)
	defer cancel()
	if err := s.repo.RecordExportAudit(auditCtx, entry); err != nil && s.logger != nil {
		s.logger.Error("record export audit failed", "error", err, "outcome", entry.Outcome)
	}
}

func statusCodeString(err error) *string {
	if err == nil {
		return nil
	}
	code := status.Code(err).String()
	return &code
}

// exportStreamWriter adapts a gRPC server stream to an io.Writer that emits
// bounded chunks, attaching resolved window metadata to the very first chunk.
type exportStreamWriter struct {
	stream        pb.LeafLabAPI_ExportReadingsServer
	start         *timestamppb.Timestamp
	end           *timestamppb.Timestamp
	zone          string
	owners        []*pb.ContentOwner
	sharedLeftOut bool
	checkAccess   func() error
	buf           []byte
	sentHeader    bool
	pendingRow    int64
}

func newExportStreamWriter(stream pb.LeafLabAPI_ExportReadingsServer, from, to time.Time, zone string, owners []*pb.ContentOwner, sharedLeftOut bool, checkAccess func() error) *exportStreamWriter {
	return &exportStreamWriter{
		stream:        stream,
		start:         timestamppb.New(from),
		end:           timestamppb.New(to),
		zone:          zone,
		owners:        owners,
		sharedLeftOut: sharedLeftOut,
		checkAccess:   checkAccess,
		buf:           make([]byte, 0, exportChunkSize),
	}
}

func (w *exportStreamWriter) markRow() {
	w.pendingRow++
}

func (w *exportStreamWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		space := exportChunkSize - len(w.buf)
		if space == 0 {
			if err := w.flush(); err != nil {
				return total - len(p), err
			}
			space = exportChunkSize
		}
		n := len(p)
		if n > space {
			n = space
		}
		w.buf = append(w.buf, p[:n]...)
		p = p[n:]
		if len(w.buf) == exportChunkSize {
			if err := w.flush(); err != nil {
				return total - len(p), err
			}
		}
	}
	return total, nil
}

func (w *exportStreamWriter) flush() error {
	if len(w.buf) == 0 && w.sentHeader {
		return nil
	}
	if w.checkAccess != nil {
		if err := w.checkAccess(); err != nil {
			return err
		}
	}
	chunk := &pb.ExportReadingsChunk{
		Payload:  append([]byte(nil), w.buf...),
		RowCount: w.pendingRow,
	}
	if !w.sentHeader {
		chunk.Start = w.start
		chunk.End = w.end
		chunk.Zone = w.zone
		chunk.SharedLeftOut = w.sharedLeftOut
		chunk.Owners = w.owners
		w.sentHeader = true
	}
	w.buf = w.buf[:0]
	w.pendingRow = 0
	return w.stream.Send(chunk)
}

// ExportReadings streams every matching reading (including invalid readings
// flagged with is_invalid) the caller owns, in CSV or Parquet format without
// truncation. Named ids the caller cannot see are NotFound. Concurrent exports
// are capped at maxConcurrentExports per replica.
func (s *LeafLabAPIServer) ExportReadings(req *pb.ExportReadingsRequest, stream pb.LeafLabAPI_ExportReadingsServer) error {
	ctx := stream.Context()
	if err := s.refuseSupportCall(ctx); err != nil {
		return err
	}
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	startedAt := nowFn().UTC()

	audit := ExportAuditEntry{
		RequestedAt: &startedAt,
		Outcome:     "error",
	}
	if claims, ok := grpcauth.ClaimsFromContext(ctx); ok && claims.Subject != "" {
		sub := claims.Subject
		audit.OIDCSub = &sub
		userID, err := s.callerUserIDForRead(ctx)
		if err == nil && userID > 0 {
			audit.UserID = &userID
		}
	}

	fail := func(outcome string, err error) error {
		audit.Outcome = outcome
		audit.ErrorCode = statusCodeString(err)
		s.recordExportAuditSafe(ctx, audit)
		return err
	}

	if req == nil {
		return fail("invalid", status.Error(codes.InvalidArgument, "request is required"))
	}
	audit.SelectionJSON = marshalExportSelection(req.Filter)

	if len(req.ProtoReflect().GetUnknown()) > 0 {
		return fail("invalid", status.Error(codes.InvalidArgument, "unknown fields are not allowed on ExportReadingsRequest"))
	}
	if req.Filter != nil && len(req.Filter.ProtoReflect().GetUnknown()) > 0 {
		return fail("invalid", status.Error(codes.InvalidArgument, "unknown fields are not allowed on ReadingFilter"))
	}

	formatName, ok := exportFormatName(req.Format)
	if !ok {
		return fail("invalid", status.Error(codes.InvalidArgument, "format must be EXPORT_FORMAT_CSV or EXPORT_FORMAT_PARQUET"))
	}
	audit.Format = &formatName

	hasPeriod := req.Period != pb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED
	hasBounds := req.From != nil || req.To != nil
	if hasPeriod && hasBounds {
		return fail("invalid", status.Error(codes.InvalidArgument, "period cannot be combined with from or to"))
	}
	if !hasPeriod && (req.From == nil || req.To == nil) {
		return fail("invalid", status.Error(codes.InvalidArgument, "either period or both from and to are required"))
	}

	var from, requestedEnd time.Time
	if !hasPeriod {
		if err := req.From.CheckValid(); err != nil {
			return fail("invalid", status.Errorf(codes.InvalidArgument, "invalid from timestamp: %v", err))
		}
		if err := req.To.CheckValid(); err != nil {
			return fail("invalid", status.Errorf(codes.InvalidArgument, "invalid to timestamp: %v", err))
		}
		from = req.From.AsTime().UTC()
		requestedEnd = req.To.AsTime().UTC()
		if !requestedEnd.After(from) {
			return fail("invalid", status.Error(codes.InvalidArgument, "to must be after from"))
		}
	}

	if req.Filter == nil ||
		(len(req.Filter.SensorIds) == 0 &&
			len(req.Filter.RegionIds) == 0 &&
			len(req.Filter.BoardIds) == 0 &&
			len(req.Filter.SensorTypes) == 0) {
		return fail("invalid", status.Error(codes.InvalidArgument, "filter must specify at least one of sensor_ids, region_ids, board_ids, or sensor_types"))
	}
	sensorIDs := dedupeSortedIDs(req.Filter.SensorIds)
	regionIDs := dedupeSortedIDs(req.Filter.RegionIds)
	boardIDs := dedupeSortedIDs(req.Filter.BoardIds)
	sensorTypes := dedupeSortedStrings(req.Filter.SensorTypes)

	tzName := req.TimeZone
	if tzName == "" {
		if audit.UserID != nil && *audit.UserID > 0 {
			saved, err := s.repo.GetUserTimeZone(ctx, *audit.UserID)
			if err != nil {
				return fail("error", status.Errorf(codes.Internal, "get user time zone: %v", err))
			}
			tzName = saved
		}
	}
	if tzName == "" {
		tzName = "UTC"
	}
	loc, err := loadZone(tzName)
	if err != nil {
		return fail("invalid", status.Error(codes.InvalidArgument, err.Error()))
	}
	audit.TimeZone = &tzName

	if hasPeriod {
		from, requestedEnd, err = resolvePeriod(req.Period, startedAt, loc)
		if err != nil {
			return fail("invalid", status.Error(codes.InvalidArgument, err.Error()))
		}
		from = from.UTC()
		requestedEnd = requestedEnd.UTC()
	}

	// Fix snapshot upper bound at export start time so readings arriving mid-export are excluded.
	effectiveEnd := requestedEnd
	if startedAt.Before(effectiveEnd) {
		effectiveEnd = startedAt
	}
	audit.RangeStart = &from
	audit.RangeEnd = &effectiveEnd
	if !effectiveEnd.After(from) {
		return fail("invalid", status.Error(codes.InvalidArgument, "effective end (clamped to start time) must be after start"))
	}

	// Named ids the caller cannot see share the NotFound answer of ids that do not exist.
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return fail("error", err)
	}
	visibleBoards, err := s.repo.ListVisibleBoards(ctx, readerID)
	if err != nil {
		return fail("error", status.Errorf(codes.Internal, "list visible boards: %v", err))
	}
	ownedRegions, err := s.repo.ListVisibleRegions(ctx, readerID)
	if err != nil {
		return fail("error", status.Errorf(codes.Internal, "list visible regions: %v", err))
	}
	allLocationSensors, err := s.repo.ListVisibleSensors(ctx, readerID)
	if err != nil {
		return fail("error", status.Errorf(codes.Internal, "list visible sensors: %v", err))
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, readerID)
	if err != nil {
		return fail("error", status.Errorf(codes.Internal, "list hidden sensors: %v", err))
	}
	canSeeSensor := func(sensorID, boardID int64) bool {
		_, onBoard := visibleBoards[boardID]
		_, onLocation := allLocationSensors[sensorID]
		return (onBoard && !hidden[sensorID]) || onLocation
	}

	var explicitSensors []querySensor
	if len(sensorIDs) > 0 {
		explicitSensors, err = s.repo.QuerySensors(ctx, sensorIDs)
		if err != nil {
			return fail("error", status.Errorf(codes.Internal, "query sensors: %v", err))
		}
		found := make(map[int64]struct{}, len(explicitSensors))
		for _, sensor := range explicitSensors {
			if canSeeSensor(sensor.SensorID, sensor.BoardID) {
				found[sensor.SensorID] = struct{}{}
			}
		}
		for _, id := range sensorIDs {
			if _, ok := found[id]; !ok {
				return fail("invalid", status.Errorf(codes.NotFound, "sensor %d not found", id))
			}
		}
	}
	for _, id := range regionIDs {
		if _, ok := ownedRegions[id]; !ok {
			return fail("invalid", status.Errorf(codes.NotFound, "region %d not found", id))
		}
	}
	namedSharedBoards := map[int64]bool{}
	for _, id := range boardIDs {
		v, ok := visibleBoards[id]
		if !ok {
			return fail("invalid", status.Errorf(codes.NotFound, "board %d not found", id))
		}
		if v.Shared {
			namedSharedBoards[id] = true
		}
	}
	if len(sensorTypes) > 0 {
		visibleTypes, err := s.repo.VisibleSensorTypeNames(ctx, readerID, sensorTypes)
		if err != nil {
			return fail("error", status.Errorf(codes.Internal, "query sensor types: %v", err))
		}
		found := make(map[string]struct{}, len(visibleTypes))
		for _, name := range visibleTypes {
			found[name] = struct{}{}
		}
		for _, name := range sensorTypes {
			if _, ok := found[name]; !ok {
				return fail("invalid", status.Errorf(codes.NotFound, "sensor type %q not found", name))
			}
		}
	}

	includeShared := req.GetIncludeShared()
	namedSharedSensorBoards := map[int64]bool{}
	for _, sensor := range explicitSensors {
		if canSeeSensor(sensor.SensorID, sensor.BoardID) && visibleBoards[sensor.BoardID].Shared {
			namedSharedSensorBoards[sensor.BoardID] = true
		}
	}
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
	selectedBoards := scopedBoards
	switch {
	case len(boardIDs) > 0:
		selectedBoards = map[int64]VisibleBoard{}
		for _, id := range boardIDs {
			selectedBoards[id] = visibleBoards[id]
		}
	case len(sensorIDs) > 0:
		selectedBoards = map[int64]VisibleBoard{}
		for _, sensor := range explicitSensors {
			if !canSeeSensor(sensor.SensorID, sensor.BoardID) {
				continue
			}
			// A sensor reached only through a location share has no visible board.
			if board, ok := visibleBoards[sensor.BoardID]; ok {
				selectedBoards[sensor.BoardID] = board
			}
		}
	}
	selectedLocationSensors := map[int64]VisibleSensor{}
	for id, vs := range scopedLocationSensors {
		switch {
		case len(boardIDs) > 0:
			// A board filter does not select location-only sensors.
		case len(sensorIDs) > 0:
			if slices.Contains(sensorIDs, id) {
				selectedLocationSensors[id] = vs
			}
		default:
			selectedLocationSensors[id] = vs
		}
	}
	selectedIDs := make([]int64, 0, len(selectedBoards))
	for id := range selectedBoards {
		selectedIDs = append(selectedIDs, id)
	}
	sort.Slice(selectedIDs, func(i, j int) bool { return selectedIDs[i] < selectedIDs[j] })

	var regions []regionInterval
	if len(regionIDs) > 0 {
		ownedRegionIDs := make([]int64, 0, len(ownedRegions))
		for id := range ownedRegions {
			ownedRegionIDs = append(ownedRegionIDs, id)
		}
		regions, err = s.repo.QueryRegionIntervals(ctx, regionIDs, ownedRegionIDs, from, effectiveEnd)
		if err != nil {
			return fail("error", status.Errorf(codes.Internal, "query region intervals: %v", err))
		}
	}
	sharedLeftOut := false
	if !includeShared && len(boardIDs) == 0 && len(sensorIDs) == 0 && len(namedSharedRegions) == 0 {
		sharedLeftOut, err = s.hasExcludedSharedQueryContent(ctx, visibleBoards, allLocationSensors, hidden, sensorTypes, regions, from, effectiveEnd)
		if err != nil {
			return fail("error", status.Errorf(codes.Internal, "check shared content: %v", err))
		}
	}

	// Non-blocking replica-wide concurrency cap (2 simultaneous exports per replica).
	sem := s.exportSemaphore()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		return fail("resource_exhausted", status.Errorf(codes.ResourceExhausted, "maximum concurrent exports (%d) reached on this replica; please retry shortly", maxConcurrentExports))
	}

	selectedLocationIDs := make([]int64, 0, len(selectedLocationSensors))
	for id := range selectedLocationSensors {
		selectedLocationIDs = append(selectedLocationIDs, id)
	}
	sort.Slice(selectedLocationIDs, func(i, j int) bool { return selectedLocationIDs[i] < selectedLocationIDs[j] })
	checkAccess := func() error {
		current, err := s.repo.ListVisibleBoards(ctx, readerID)
		if err != nil {
			return status.Errorf(codes.Internal, "check export access: %v", err)
		}
		for _, id := range selectedIDs {
			if _, ok := current[id]; !ok {
				return status.Error(codes.PermissionDenied, "access to exported content ended")
			}
		}
		currentLoc, err := s.repo.ListVisibleSensors(ctx, readerID)
		if err != nil {
			return status.Errorf(codes.Internal, "check export access: %v", err)
		}
		for _, id := range selectedLocationIDs {
			if _, ok := currentLoc[id]; !ok {
				return status.Error(codes.PermissionDenied, "access to exported content ended")
			}
		}
		return nil
	}
	locationOwners := map[string]bool{}
	for _, vs := range selectedLocationSensors {
		locationOwners[vs.OwnerDisplayName] = true
	}
	owners := appendLocationOwners(contentOwnersForBoards(selectedBoards), locationOwners)
	sw := newExportStreamWriter(stream, from, effectiveEnd, tzName, owners, sharedLeftOut, checkAccess)
	var writer exportRowWriter
	switch req.Format {
	case pb.ExportFormat_EXPORT_FORMAT_CSV:
		writer, err = newCSVExportWriter(sw, sw.markRow)
	case pb.ExportFormat_EXPORT_FORMAT_PARQUET:
		writer, err = newParquetExportWriter(sw, defaultParquetRowGroupSize, sw.markRow)
	}
	if err != nil {
		return fail("error", status.Errorf(codes.Internal, "init export writer: %v", err))
	}

	var rowCount int64
	audit.RowCount = &rowCount

	params := exportQueryParams{
		SensorIDs:       sensorIDs,
		BoardIDs:        boardIDs,
		SensorTypes:     sensorTypes,
		Regions:         regions,
		From:            from,
		To:              effectiveEnd,
		VisibleBoards:   make([]VisibleBoard, 0, len(selectedBoards)),
		HiddenSensorIDs: make([]int64, 0, len(hidden)),
		OwnedRegions:    make([]VisibleRegion, 0, len(ownedRegions)),
	}
	for _, id := range selectedIDs {
		params.VisibleBoards = append(params.VisibleBoards, selectedBoards[id])
	}
	for _, id := range selectedLocationIDs {
		params.VisibleSensors = append(params.VisibleSensors, selectedLocationSensors[id])
	}
	for id := range hidden {
		params.HiddenSensorIDs = append(params.HiddenSensorIDs, id)
	}
	for _, r := range ownedRegions {
		params.OwnedRegions = append(params.OwnedRegions, r)
	}

	streamErr := s.repo.StreamExportReadings(ctx, params, func(row ExportRow) error {
		if board, ok := selectedBoards[row.BoardID]; ok {
			row.AccessLevel = boardAccessLevelString(board)
			if board.Shared {
				row.OwnerDisplayName = board.OwnerDisplayName
			}
		} else if vs, ok := selectedLocationSensors[row.SensorID]; ok {
			row.AccessLevel = string(AccessView)
			row.OwnerDisplayName = vs.OwnerDisplayName
		}
		if err := writer.WriteRow(row); err != nil {
			return err
		}
		rowCount++
		return nil
	})
	if streamErr != nil {
		if _, ok := status.FromError(streamErr); ok {
			return fail("error", streamErr)
		}
		return fail("error", status.Errorf(codes.Internal, "stream export readings: %v", streamErr))
	}

	if err := writer.Close(); err != nil {
		return fail("error", status.Errorf(codes.Internal, "finalize export stream: %v", err))
	}
	if err := sw.flush(); err != nil {
		return fail("error", err)
	}

	audit.Outcome = "ok"
	s.recordExportAuditSafe(ctx, audit)
	if s.logger != nil {
		s.logger.Info("readings exported",
			"format", formatName,
			"from", from,
			"to", effectiveEnd,
			"time_zone", tzName,
			"row_count", rowCount,
		)
	}
	return nil
}

// StreamExportReadings streams every matching reading row (valid and invalid)
// in [params.From, params.To) from the caller's visible boards, each from its
// history window start, in deterministic chronological order without buffering
// the full result set in memory. Location columns are empty for other owners' regions.
func (r *Repository) StreamExportReadings(ctx context.Context, params exportQueryParams, emit func(ExportRow) error) error {
	// Visibility arrays are always non-nil: a nil array binds as NULL and would
	// make the hidden-sensor filter drop every row.
	visBoardIDs := make([]int64, 0, len(params.VisibleBoards))
	visBoardFroms := make([]time.Time, 0, len(params.VisibleBoards))
	for _, b := range params.VisibleBoards {
		visBoardIDs = append(visBoardIDs, b.BoardID)
		visBoardFroms = append(visBoardFroms, b.HistoryFrom)
	}
	hiddenIDs := make([]int64, 0, len(params.HiddenSensorIDs))
	hiddenIDs = append(hiddenIDs, params.HiddenSensorIDs...)
	var locSensorIDs, locRegionIDs []int64
	var locFroms, locTos []time.Time
	for _, vs := range params.VisibleSensors {
		if vs.Limit == nil {
			continue
		}
		intervals, err := r.QueryRegionIntervals(ctx, vs.RootRegionIDs, vs.Limit.RegionIDs, params.From, params.To)
		if err != nil {
			return fmt.Errorf("query export location intervals: %w", err)
		}
		intervals = limitRegionIntervals(intervals, vs.Limit)
		if len(params.Regions) > 0 {
			intervals = intersectRegionIntervals(intervals, params.Regions)
		}
		for _, iv := range intervals {
			locSensorIDs = append(locSensorIDs, vs.SensorID)
			locRegionIDs = append(locRegionIDs, iv.RegionID)
			locFroms = append(locFroms, iv.ValidFrom)
			locTos = append(locTos, iv.ValidTo)
		}
	}
	regionIDs := make([]int64, 0, len(params.OwnedRegions))
	regionPaths := make([]string, 0, len(params.OwnedRegions))
	regionOwners := make([]string, 0, len(params.OwnedRegions))
	for _, reg := range params.OwnedRegions {
		regionIDs = append(regionIDs, reg.RegionID)
		regionPaths = append(regionPaths, reg.Path)
		regionOwners = append(regionOwners, reg.OwnerDisplayName)
	}

	// $3/$4 are the visible boards and their history starts, $5 the hidden
	// sensors, $6-$8 the owned regions' ids, paths and owner names.
	args := []any{params.From, params.To, visBoardIDs, visBoardFroms, hiddenIDs, regionIDs, regionPaths, regionOwners}
	argIdx := 9

	where := `sr.recorded_at >= $1 AND sr.recorded_at < $2 AND sr.sensor_id <> ALL($5::bigint[])`
	if len(locSensorIDs) > 0 {
		where += fmt.Sprintf(` AND (vb.board_id IS NOT NULL OR EXISTS (
			SELECT 1
			FROM unnest($%d::bigint[], $%d::bigint[], $%d::timestamptz[], $%d::timestamptz[])
			  AS li(sensor_id, region_id, valid_from, valid_to)
			WHERE sr.sensor_id = li.sensor_id
			  AND sr.region_id = li.region_id
			  AND sr.recorded_at >= li.valid_from
			  AND sr.recorded_at < li.valid_to
		))`, argIdx, argIdx+1, argIdx+2, argIdx+3)
		args = append(args, locSensorIDs, locRegionIDs, locFroms, locTos)
		argIdx += 4
	} else {
		where += ` AND vb.board_id IS NOT NULL`
	}
	if len(params.SensorIDs) > 0 {
		where += fmt.Sprintf(" AND sr.sensor_id = ANY($%d::bigint[])", argIdx)
		args = append(args, params.SensorIDs)
		argIdx++
	}
	if len(params.BoardIDs) > 0 {
		where += fmt.Sprintf(" AND s.board_id = ANY($%d::bigint[])", argIdx)
		args = append(args, params.BoardIDs)
		argIdx++
	}
	if len(params.Regions) > 0 {
		clause, rArgs := regionFilterClause("sr", params.Regions, params.From, params.To, argIdx)
		where += " AND " + clause
		args = append(args, rArgs...)
		argIdx += len(rArgs)
	}
	if len(params.SensorTypes) > 0 {
		where += fmt.Sprintf(" AND COALESCE(mh.sensor_type, st.name) = ANY($%d::text[])", argIdx)
		args = append(args, params.SensorTypes)
		argIdx++
	}

	inferredExpr := "FALSE"
	if len(params.Regions) > 0 {
		var infIDs []int64
		var infFroms, infTos []time.Time
		for _, iv := range params.Regions {
			if iv.Inferred {
				infIDs = append(infIDs, iv.RegionID)
				infFroms = append(infFroms, iv.ValidFrom)
				infTos = append(infTos, iv.ValidTo)
			}
		}
		if len(infIDs) > 0 {
			exactIDs, exactFroms, exactTos := unpackExactRegionIntervals(params.Regions)
			if len(exactIDs) == 0 {
				inferredExpr = fmt.Sprintf(`EXISTS (
					SELECT 1
					FROM unnest($%d::bigint[], $%d::timestamptz[], $%d::timestamptz[]) AS ri(region_id, valid_from, valid_to)
					WHERE sr.region_id = ri.region_id
					  AND sr.recorded_at >= ri.valid_from
					  AND sr.recorded_at < ri.valid_to
				)`, argIdx, argIdx+1, argIdx+2)
				args = append(args, infIDs, infFroms, infTos)
				argIdx += 3
			} else {
				inferredExpr = fmt.Sprintf(`(EXISTS (
					SELECT 1
					FROM unnest($%d::bigint[], $%d::timestamptz[], $%d::timestamptz[]) AS ri(region_id, valid_from, valid_to)
					WHERE sr.region_id = ri.region_id
					  AND sr.recorded_at >= ri.valid_from
					  AND sr.recorded_at < ri.valid_to
				) AND NOT EXISTS (
					SELECT 1
					FROM unnest($%d::bigint[], $%d::timestamptz[], $%d::timestamptz[]) AS ex(region_id, valid_from, valid_to)
					WHERE sr.region_id = ex.region_id
					  AND sr.recorded_at >= ex.valid_from
					  AND sr.recorded_at < ex.valid_to
				))`, argIdx, argIdx+1, argIdx+2, argIdx+3, argIdx+4, argIdx+5)
				args = append(args, infIDs, infFroms, infTos, exactIDs, exactFroms, exactTos)
				argIdx += 6
			}
		}
	}

	query := fmt.Sprintf(`
		SELECT
			sr.recorded_at,
			sr.value,
			COALESCE(mh.unit, s.unit)                 AS unit,
			COALESCE(mh.sensor_type, st.name)         AS sensor_type,
			s.sensor_id,
			COALESCE(snh.name, s.name)                AS sensor_name,
			b.board_id,
			COALESCE(NULLIF(b.name, ''), b.device_id) AS board_name,
			COALESCE(orr.path_name, '')               AS location_path,
			%s                                        AS placement_inferred,
			COALESCE(orr.owner_name, '')              AS owner_display_name,
			(NOT sr.valid)                            AS is_invalid
		FROM sensor_reading sr
		JOIN sensor s ON s.sensor_id = sr.sensor_id
		LEFT JOIN unnest($3::bigint[], $4::timestamptz[]) AS vb(board_id, history_from)
		  ON vb.board_id = s.board_id AND sr.recorded_at >= vb.history_from
		JOIN board b ON b.board_id = s.board_id
		JOIN sensor_type st ON st.sensor_type_id = s.sensor_type_id
		LEFT JOIN sensor_name_history snh
		  ON snh.sensor_id = s.sensor_id AND snh.valid_to IS NULL
		LEFT JOIN LATERAL (
			SELECT h.unit, mst.name AS sensor_type
			FROM sensor_measure_history h
			JOIN sensor_type mst ON mst.sensor_type_id = h.sensor_type_id
			WHERE h.sensor_id = sr.sensor_id
			  AND h.valid_from <= sr.recorded_at
			  AND (h.valid_to IS NULL OR h.valid_to > sr.recorded_at)
			ORDER BY h.valid_from DESC
			LIMIT 1
		) mh ON TRUE
		LEFT JOIN unnest($6::bigint[], $7::text[], $8::text[]) AS orr(region_id, path_name, owner_name)
		  ON orr.region_id = sr.region_id
		WHERE %s
		ORDER BY sr.recorded_at ASC, sr.sensor_id ASC, sr.reading_id ASC
	`, inferredExpr, where)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query export readings: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var row ExportRow
		if err := rows.Scan(
			&row.RecordedAt,
			&row.Value,
			&row.Unit,
			&row.SensorType,
			&row.SensorID,
			&row.SensorName,
			&row.BoardID,
			&row.BoardName,
			&row.LocationPath,
			&row.PlacementInferred,
			&row.OwnerDisplayName,
			&row.IsInvalid,
		); err != nil {
			return fmt.Errorf("scan export reading: %w", err)
		}
		if err := emit(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate export readings: %w", err)
	}
	return nil
}
