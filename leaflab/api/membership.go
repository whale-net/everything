package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SensorFilter specifies optional filters for ListSensors.
// Nil pointer fields are ignored.
type SensorFilter struct {
	RegionID   *int64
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
}

// membershipStore is the subset of *Repository methods used by dashboard
// membership RPCs (ListSensorTypes, ListSensors).
type membershipStore interface {
	ListSensorTypes(ctx context.Context) ([]string, error)
	ListSensors(ctx context.Context, filter SensorFilter) ([]SensorSummaryRow, error)
}

// ListSensorTypes returns alphabetically ordered distinct sensor type names
// present on sensors. Reads are currently unscoped by ownership (C22 deferred),
// matching QueryReadings and GetRegionTree.
func (r *Repository) ListSensorTypes(ctx context.Context) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT st.name
		FROM sensor s
		JOIN sensor_type st ON st.sensor_type_id = s.sensor_type_id
		ORDER BY st.name
	`)
	if err != nil {
		return nil, fmt.Errorf("list sensor types: %w", err)
	}
	defer rows.Close()

	out := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan sensor type: %w", err)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// ListSensors returns every sensor matching filter, whatever its state. RegionID is inclusive
// of descendants over the current tree (v_region_path from the open
// sensor_region_history row). Reads are currently unscoped by ownership
// (C22 deferred), matching QueryReadings and GetRegionTree.
func (r *Repository) ListSensors(ctx context.Context, filter SensorFilter) ([]SensorSummaryRow, error) {
	var where []string
	var args []any

	if filter.RegionID != nil {
		args = append(args, *filter.RegionID)
		where = append(where, fmt.Sprintf("$%d = ANY(rp.path_ids)", len(args)))
	}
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

// ListSensorTypes returns alphabetically ordered distinct sensor types visible
// to the caller, using the same auth path as QueryReadings.
func (s *LeafLabAPIServer) ListSensorTypes(ctx context.Context, _ *pb.ListSensorTypesRequest) (*pb.ListSensorTypesResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}

	types, err := s.repo.ListSensorTypes(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor types: %v", err)
	}
	if types == nil {
		types = make([]string, 0)
	}
	return &pb.ListSensorTypesResponse{SensorTypes: types}, nil
}

// ListSensors returns the sensors visible to the caller matching the
// optional region, board, and sensor-type filters. A signed-in user sees every
// board's sensors; a credential only those on boards its owner owns.
func (s *LeafLabAPIServer) ListSensors(ctx context.Context, req *pb.ListSensorsRequest) (*pb.ListSensorsResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}

	var filter SensorFilter
	if req != nil {
		filter.RegionID = req.RegionId
		filter.BoardID = req.BoardId
		filter.SensorType = req.SensorType
		filter.NameQuery = req.NameQuery
	}
	if filter.BoardID != nil {
		if err := s.requireOwnBoardForCredential(ctx, *filter.BoardID); err != nil {
			return nil, err
		}
	}

	rows, err := s.repo.ListSensors(ctx, filter)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensors: %v", err)
	}
	if isCredentialCall(ctx) {
		boards, err := s.listBoardsForCaller(ctx)
		if err != nil {
			return nil, err
		}
		owned := make(map[int64]bool, len(boards))
		for _, b := range boards {
			owned[b.BoardID] = true
		}
		rows = slices.DeleteFunc(rows, func(r SensorSummaryRow) bool { return !owned[r.BoardID] })
	}

	sensors := make([]*pb.SensorSummary, 0, len(rows))
	for _, row := range rows {
		sensors = append(sensors, &pb.SensorSummary{
			SensorId:            row.SensorID,
			SensorName:          row.SensorName,
			BoardId:             row.BoardID,
			BoardName:           row.BoardName,
			SensorType:          row.SensorType,
			Unit:                row.Unit,
			CurrentLocationPath: row.CurrentLocationPath,
			RegionId:            row.RegionID,
			State:               SensorStateOf(row.Retired, row.MissingFromReport),
			LastHeard:           lastHeardProto(row.LastHeardAt),
		})
	}
	return &pb.ListSensorsResponse{Sensors: sensors}, nil
}
