package main

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SensorFilter specifies optional filters for Repository.ListSensors.
// Nil pointer fields are ignored. The region filter is applied in Go by
// visibleSensorRows, against the caller's own regions.
type SensorFilter struct {
	BoardID    *int64
	SensorType *string
	NameQuery  *string
}

// SensorSummaryRow is one sensor's current metadata and placement path.
type SensorSummaryRow struct {
	SensorID            int64
	SensorName          string
	BoardID             int64
	BoardName           string
	SensorType          string
	Unit                string
	CurrentLocationPath string
	RegionID            *int64
	Retired             bool
	MissingFromReport   bool
	LastHeardAt         *time.Time // nil when never read
	// PlacedSomewhereNotShared is set by visibleSensorRows when the sensor is
	// placed in a location the caller may not be shown (M17-04).
	PlacedSomewhereNotShared bool
}

// membershipStore is the subset of *Repository methods used by dashboard
// membership RPCs (ListSensors, and through it ListSensorTypes).
type membershipStore interface {
	ListSensors(ctx context.Context, filter SensorFilter) ([]SensorSummaryRow, error)
}

// ListSensors returns every sensor on any board matching filter, whatever its
// state, with its placement path over the current tree. It is unscoped by
// ownership: the RPCs reach it only through visibleSensorRows.
func (r *Repository) ListSensors(ctx context.Context, filter SensorFilter) ([]SensorSummaryRow, error) {
	var where []string
	var args []any

	if filter.BoardID != nil {
		args = append(args, *filter.BoardID)
		where = append(where, fmt.Sprintf("s.board_id = $%d", len(args)))
	}
	if filter.SensorType != nil {
		args = append(args, *filter.SensorType)
		where = append(where, fmt.Sprintf("st.name = $%d", len(args)))
	}
	if filter.NameQuery != nil {
		if q := strings.TrimSpace(*filter.NameQuery); q != "" {
			args = append(args, q)
			where = append(where, fmt.Sprintf("POSITION(LOWER($%d) IN LOWER(COALESCE(snh.name, s.name))) > 0", len(args)))
		}
	}

	query := `
		SELECT
			s.sensor_id,
			COALESCE(snh.name, s.name) AS sensor_name,
			s.board_id,
			COALESCE(b.name, '')       AS board_name,
			st.name                    AS sensor_type,
			s.unit,
			COALESCE(rp.path_name, '') AS current_location_path,
			srh.region_id,
			` + sensorRetiredSQL + `,
			` + sensorMissingFromReportSQL + `,
			lr.recorded_at
		FROM sensor s
		JOIN board b ON b.board_id = s.board_id
		JOIN sensor_type st ON st.sensor_type_id = s.sensor_type_id
		LEFT JOIN sensor_name_history snh
			ON snh.sensor_id = s.sensor_id AND snh.valid_to IS NULL
		LEFT JOIN sensor_region_history srh
			ON srh.sensor_id = s.sensor_id AND srh.valid_to IS NULL
		LEFT JOIN v_region_path rp
			ON rp.region_id = srh.region_id
		LEFT JOIN LATERAL (
			SELECT sr.recorded_at
			FROM sensor_reading sr
			WHERE sr.sensor_id = s.sensor_id
			ORDER BY sr.recorded_at DESC
			LIMIT 1
		) lr ON TRUE
	`
	if len(where) > 0 {
		query += "WHERE " + strings.Join(where, " AND ") + "\n"
	}
	query += "ORDER BY st.name, s.board_id, s.sensor_id"

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list sensors: %w", err)
	}
	defer rows.Close()

	out := make([]SensorSummaryRow, 0)
	for rows.Next() {
		var row SensorSummaryRow
		if err := rows.Scan(
			&row.SensorID,
			&row.SensorName,
			&row.BoardID,
			&row.BoardName,
			&row.SensorType,
			&row.Unit,
			&row.CurrentLocationPath,
			&row.RegionID,
			&row.Retired,
			&row.MissingFromReport,
			&row.LastHeardAt,
		); err != nil {
			return nil, fmt.Errorf("scan sensor summary: %w", err)
		}
		row.Unit = seriesUnit(row.SensorType, row.Unit)
		out = append(out, row)
	}
	return out, rows.Err()
}

// sensorReadScope is the part of the sensor tables one caller may read.
type sensorReadScope struct {
	ReaderID        int64
	boards          map[int64]VisibleBoard
	regions         map[int64]VisibleRegion
	locationSensors map[int64]VisibleSensor
	hidden          map[int64]bool
}

// sensorScopeFor loads the caller's read scope. A caller with no leaflab_user
// row gets an empty scope.
func (s *LeafLabAPIServer) sensorScopeFor(ctx context.Context) (sensorReadScope, error) {
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return sensorReadScope{}, err
	}
	boards, err := s.repo.ListVisibleBoards(ctx, readerID)
	if err != nil {
		return sensorReadScope{}, status.Errorf(codes.Internal, "list visible boards: %v", err)
	}
	regions, err := s.repo.ListVisibleRegions(ctx, readerID)
	if err != nil {
		return sensorReadScope{}, status.Errorf(codes.Internal, "list visible regions: %v", err)
	}
	locationSensors, err := s.repo.ListVisibleSensors(ctx, readerID)
	if err != nil {
		return sensorReadScope{}, status.Errorf(codes.Internal, "list visible sensors: %v", err)
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, readerID)
	if err != nil {
		return sensorReadScope{}, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}
	return sensorReadScope{ReaderID: readerID, boards: boards, regions: regions, locationSensors: locationSensors, hidden: hidden}, nil
}

// visibleSensorRows returns the sensors in scope that match req's filters.
// A board or region filter outside scope gets the same NotFound as an unknown
// id. A sensor on a board outside scope, or hidden, is dropped. A sensor
// placed in a region the caller does not own is listed as unplaced, and a
// LastHeard before the board's history window is nil. A nil req applies no
// filters.
func (s *LeafLabAPIServer) visibleSensorRows(ctx context.Context, scope sensorReadScope, req *pb.ListSensorsRequest) ([]SensorSummaryRow, error) {
	var filter SensorFilter
	var regionID *int64
	if req != nil {
		filter.BoardID = req.BoardId
		filter.SensorType = req.SensorType
		filter.NameQuery = req.NameQuery
		regionID = req.RegionId
	}
	if filter.BoardID != nil {
		if _, ok := scope.boards[*filter.BoardID]; !ok {
			return nil, status.Errorf(codes.NotFound, "board %d not found", *filter.BoardID)
		}
	}
	if regionID != nil {
		if _, ok := scope.regions[*regionID]; !ok {
			return nil, status.Errorf(codes.NotFound, "region %d not found", *regionID)
		}
	}

	rows, err := s.repo.ListSensors(ctx, filter)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensors: %v", err)
	}
	out := make([]SensorSummaryRow, 0, len(rows))
	for _, row := range rows {
		board, onBoard := scope.boards[row.BoardID]
		if !onBoard || scope.hidden[row.SensorID] {
			continue
		}
		var region VisibleRegion
		owned := false
		if row.RegionID != nil {
			region, owned = scope.regions[*row.RegionID]
		}
		// The region filter includes descendants, but only through regions the
		// caller owns: a path that crosses another owner's region does not count.
		if regionID != nil && !(owned && slices.Contains(region.PathIDs, *regionID)) {
			continue
		}
		row.LastHeardAt = historyWindowTime(board, row.LastHeardAt)
		if owned {
			row.CurrentLocationPath = region.Path
		} else {
			row.PlacedSomewhereNotShared = row.RegionID != nil && board.HidesPlacement()
			row.RegionID = nil
			row.CurrentLocationPath = ""
		}
		out = append(out, row)
	}
	shared, err := s.locationSensorRows(ctx, scope, filter, regionID)
	if err != nil {
		return nil, err
	}
	out = append(out, shared...)
	return out, nil
}

// locationSensorRows returns the summary rows for sensors the caller reaches
// only through a household location share (M17-05): the owner's sensors
// currently placed in a shared location or one of the owner's locations
// beneath it, their location shown as the shared location's path and their
// last heard narrowed to readings recorded inside it. regionID, when set,
// keeps only sensors inside that location's subtree.
func (s *LeafLabAPIServer) locationSensorRows(ctx context.Context, scope sensorReadScope, filter SensorFilter, regionID *int64) ([]SensorSummaryRow, error) {
	if len(scope.locationSensors) == 0 {
		return nil, nil
	}
	rows, err := s.repo.ListSensors(ctx, filter)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list location sensors: %v", err)
	}
	var out []SensorSummaryRow
	for _, row := range rows {
		vs, ok := scope.locationSensors[row.SensorID]
		if !ok || row.RegionID == nil {
			continue
		}
		region, ok := scope.regions[*row.RegionID]
		if !ok || !region.Shared {
			continue
		}
		if regionID != nil && !slices.Contains(region.PathIDs, *regionID) {
			continue
		}
		row.CurrentLocationPath = region.Path
		row.PlacedSomewhereNotShared = false
		lastHeard, err := s.locationSensorLastHeard(ctx, row.SensorID, row.LastHeardAt, vs)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "location sensor last heard: %v", err)
		}
		row.LastHeardAt = lastHeard
		out = append(out, row)
	}
	return out, nil
}

// locationSensorLastHeard narrows a location-shared sensor's last heard time
// to the latest reading recorded inside the shared subtree within its window
// (M17-05): a reading taken elsewhere is not disclosed. raw is the sensor's
// latest reading overall, so no visible reading can be later than it.
func (s *LeafLabAPIServer) locationSensorLastHeard(ctx context.Context, sensorID int64, raw *time.Time, vs VisibleSensor) (*time.Time, error) {
	if raw == nil || vs.Limit == nil || !vs.Limit.Limited() {
		return raw, nil
	}
	from, to, ok := windowBounds(time.Time{}, raw.Add(time.Nanosecond), vs.Limit)
	if !ok {
		return nil, nil
	}
	var regions []regionInterval
	if len(vs.Limit.RegionIDs) > 0 {
		intervals, err := s.repo.QueryRegionIntervals(ctx, vs.RootRegionIDs, vs.Limit.RegionIDs, from, to)
		if err != nil {
			return nil, fmt.Errorf("query location region intervals: %w", err)
		}
		regions = limitRegionIntervals(intervals, vs.Limit)
		if len(regions) == 0 {
			return nil, nil
		}
	}
	return s.repo.LatestReadingAtInRegions(ctx, sensorID, from, to, regions)
}

// ListSensorTypes returns the alphabetically ordered distinct sensor types of
// the caller's visible sensors: owned only unless include_shared is set.
func (s *LeafLabAPIServer) ListSensorTypes(ctx context.Context, req *pb.ListSensorTypesRequest) (*pb.ListSensorTypesResponse, error) {
	scope, err := s.sensorScopeFor(ctx)
	if err != nil {
		return nil, err
	}
	supportReq, supportActive, err := s.resolveSupportRead(ctx, scope.ReaderID)
	if err != nil {
		return nil, err
	}
	rows, err := s.visibleSensorRows(ctx, scope, nil)
	if err != nil {
		return nil, err
	}

	includeShared := req.GetIncludeShared()
	seen := make(map[string]bool, len(rows))
	types := make([]string, 0)
	sharedLeftOut := false
	for _, row := range rows {
		if board, ok := scope.boards[row.BoardID]; ok {
			if board.Shared && !includeShared {
				sharedLeftOut = true
				continue
			}
		} else if _, ok := scope.locationSensors[row.SensorID]; ok {
			if !includeShared {
				sharedLeftOut = true
				continue
			}
		} else {
			continue
		}
		if !seen[row.SensorType] {
			seen[row.SensorType] = true
			types = append(types, row.SensorType)
		}
	}
	sort.Strings(types)
	if supportActive {
		views := make([]supportView, 0, len(rows))
		for _, row := range rows {
			if seen[row.SensorType] {
				views = append(views, supportView{Kind: SupportViewSensor, ItemID: row.SensorID, Name: row.SensorName})
			}
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	return &pb.ListSensorTypesResponse{SensorTypes: types, SharedLeftOut: sharedLeftOut}, nil
}

// ListSensors returns the caller's visible sensors matching the optional
// region, board, sensor-type and name filters. By default it covers owned
// boards only, unless include_shared is set or the board filter names a shared
// board.
func (s *LeafLabAPIServer) ListSensors(ctx context.Context, req *pb.ListSensorsRequest) (*pb.ListSensorsResponse, error) {
	scope, err := s.sensorScopeFor(ctx)
	if err != nil {
		return nil, err
	}
	supportReq, supportActive, err := s.resolveSupportRead(ctx, scope.ReaderID)
	if err != nil {
		return nil, err
	}
	rows, err := s.visibleSensorRows(ctx, scope, req)
	if err != nil {
		return nil, err
	}

	includeShared := req.GetIncludeShared()
	if req != nil && req.BoardId != nil {
		if b, ok := scope.boards[*req.BoardId]; ok && b.Shared {
			includeShared = true
		}
	}
	if req != nil && req.RegionId != nil {
		if r, ok := scope.regions[*req.RegionId]; ok && r.Shared {
			includeShared = true
		}
	}
	sensors := make([]*pb.SensorSummary, 0, len(rows))
	sharedLeftOut := false
	for _, row := range rows {
		board, onBoard := scope.boards[row.BoardID]
		locationSensor, onLocation := scope.locationSensors[row.SensorID]
		if !onBoard && !onLocation {
			continue
		}
		if onBoard && board.Shared && !includeShared {
			sharedLeftOut = true
			continue
		}
		if onLocation && !includeShared {
			sharedLeftOut = true
			continue
		}
		ownerDisplayName := board.OwnerDisplayName
		accessLevel := boardAccessLevelString(board)
		if onLocation {
			ownerDisplayName = locationSensor.OwnerDisplayName
			accessLevel = string(AccessView)
		}
		sensors = append(sensors, &pb.SensorSummary{
			SensorId:                 row.SensorID,
			SensorName:               row.SensorName,
			BoardId:                  row.BoardID,
			BoardName:                row.BoardName,
			SensorType:               row.SensorType,
			Unit:                     row.Unit,
			CurrentLocationPath:      row.CurrentLocationPath,
			RegionId:                 row.RegionID,
			State:                    SensorStateOf(row.Retired, row.MissingFromReport),
			LastHeard:                lastHeardProto(row.LastHeardAt),
			OwnerDisplayName:         ownerDisplayName,
			AccessLevel:              accessLevel,
			PlacedSomewhereNotShared: row.PlacedSomewhereNotShared,
		})
	}
	if supportActive {
		views := make([]supportView, 0, len(sensors))
		for _, sensor := range sensors {
			views = append(views, supportView{Kind: SupportViewSensor, ItemID: sensor.SensorId, Name: sensor.SensorName})
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	return &pb.ListSensorsResponse{Sensors: sensors, SharedLeftOut: sharedLeftOut}, nil
}
