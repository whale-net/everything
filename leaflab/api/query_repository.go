package main

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// querySensor is the per-sensor metadata a reading query labels its series with.
type querySensor struct {
	SensorID   int64
	BoardID    int64
	BoardName  string
	Name       string
	SensorType string
	Unit       string
}

// timeRange is a half-open [From, To) time slice.
type timeRange struct {
	From time.Time
	To   time.Time
}

// measureInterval is one sensor_measure_history row clamped to the query range [from, to).
type measureInterval struct {
	SensorID   int64
	SensorType string
	Unit       string
	ValidFrom  time.Time
	ValidTo    time.Time
}

// regionInterval is a half-open [ValidFrom, ValidTo) interval during which a
// region was one of the requested regions (Inferred=false) or a descendant of
// one via region_parent_history.
type regionInterval struct {
	RegionID  int64
	ValidFrom time.Time
	ValidTo   time.Time
	Inferred  bool
}

// sensorTimeSlice identifies a (sensor, [From, To)) slice for placement inference checks.
type sensorTimeSlice struct {
	SensorID int64
	From     time.Time
	To       time.Time
}

// seriesLocationSlice tags a (sensor, [From, To)) slice with its planned series index
// so reading-time location paths can be resolved in a single batched query.
type seriesLocationSlice struct {
	SeriesIdx int
	SensorID  int64
	From      time.Time
	To        time.Time
}

func unpackRegionIntervals(intervals []regionInterval) (ids []int64, froms, tos []time.Time) {
	if len(intervals) == 0 {
		return nil, nil, nil
	}
	ids = make([]int64, len(intervals))
	froms = make([]time.Time, len(intervals))
	tos = make([]time.Time, len(intervals))
	for i, iv := range intervals {
		ids[i] = iv.RegionID
		froms[i] = iv.ValidFrom
		tos[i] = iv.ValidTo
	}
	return ids, froms, tos
}

// mergeRegionIntervals coalesces overlapping or adjacent [ValidFrom, ValidTo)
// intervals per RegionID (ignoring Inferred) so SQL predicates stay minimal.
func mergeRegionIntervals(intervals []regionInterval) []regionInterval {
	if len(intervals) == 0 {
		return nil
	}
	sorted := make([]regionInterval, 0, len(intervals))
	for _, iv := range intervals {
		if iv.ValidTo.After(iv.ValidFrom) {
			sorted = append(sorted, iv)
		}
	}
	if len(sorted) == 0 {
		return nil
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].RegionID != sorted[j].RegionID {
			return sorted[i].RegionID < sorted[j].RegionID
		}
		if !sorted[i].ValidFrom.Equal(sorted[j].ValidFrom) {
			return sorted[i].ValidFrom.Before(sorted[j].ValidFrom)
		}
		return sorted[i].ValidTo.Before(sorted[j].ValidTo)
	})
	merged := make([]regionInterval, 0, len(sorted))
	cur := sorted[0]
	for _, next := range sorted[1:] {
		if next.RegionID == cur.RegionID && !next.ValidFrom.After(cur.ValidTo) {
			if next.ValidTo.After(cur.ValidTo) {
				cur.ValidTo = next.ValidTo
			}
			continue
		}
		merged = append(merged, cur)
		cur = next
	}
	merged = append(merged, cur)
	return merged
}

// regionFilterClause returns a SQL predicate (without leading AND) and bound
// args for filtering alias.region_id / alias.recorded_at against regions over
// [from, to). Regions whose merged interval covers all of [from, to) use a
// simple = ANY($n::bigint[]) check instead of a per-row unnest SubPlan.
func regionFilterClause(alias string, regions []regionInterval, from, to time.Time, startArg int) (clause string, args []any) {
	merged := mergeRegionIntervals(regions)
	if len(merged) == 0 {
		return "FALSE", nil
	}
	var fullIDs []int64
	var partial []regionInterval
	for _, iv := range merged {
		if !iv.ValidFrom.After(from) && !iv.ValidTo.Before(to) {
			fullIDs = append(fullIDs, iv.RegionID)
		} else {
			partial = append(partial, iv)
		}
	}
	if len(partial) == 0 {
		return fmt.Sprintf("%s.region_id = ANY($%d::bigint[])", alias, startArg), []any{fullIDs}
	}
	pIDs, pFroms, pTos := unpackRegionIntervals(partial)
	if len(fullIDs) == 0 {
		return fmt.Sprintf(`EXISTS (
			SELECT 1
			FROM unnest($%d::bigint[], $%d::timestamptz[], $%d::timestamptz[]) AS ri(region_id, valid_from, valid_to)
			WHERE %s.region_id = ri.region_id
			  AND %s.recorded_at >= ri.valid_from
			  AND %s.recorded_at < ri.valid_to
		)`, startArg, startArg+1, startArg+2, alias, alias, alias), []any{pIDs, pFroms, pTos}
	}
	return fmt.Sprintf(`(%s.region_id = ANY($%d::bigint[]) OR EXISTS (
			SELECT 1
			FROM unnest($%d::bigint[], $%d::timestamptz[], $%d::timestamptz[]) AS ri(region_id, valid_from, valid_to)
			WHERE %s.region_id = ri.region_id
			  AND %s.recorded_at >= ri.valid_from
			  AND %s.recorded_at < ri.valid_to
		))`, alias, startArg, startArg+1, startArg+2, startArg+3, alias, alias, alias), []any{fullIDs, pIDs, pFroms, pTos}
}

func unpackExactRegionIntervals(intervals []regionInterval) (ids []int64, froms, tos []time.Time) {
	for _, iv := range intervals {
		if iv.Inferred {
			continue
		}
		ids = append(ids, iv.RegionID)
		froms = append(froms, iv.ValidFrom)
		tos = append(tos, iv.ValidTo)
	}
	return ids, froms, tos
}

// bucketAgg is one non-empty bucket: its index into the bounds slice and its aggregates.
type bucketAgg struct {
	Index   int
	Avg     float64
	Min     float64
	MinTime time.Time
	Max     float64
	MaxTime time.Time
	Count   uint32
}

// QuerySensors returns metadata for the given sensor ids; unknown ids are absent.
func (r *Repository) QuerySensors(ctx context.Context, sensorIDs []int64) ([]querySensor, error) {
	if len(sensorIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT
			s.sensor_id,
			s.board_id,
			COALESCE(NULLIF(b.name, ''), b.device_id) AS board_name,
			COALESCE(snh.name, s.name)               AS name,
			st.name                                  AS sensor_type,
			s.unit
		FROM sensor s
		JOIN board b ON b.board_id = s.board_id
		JOIN sensor_type st ON st.sensor_type_id = s.sensor_type_id
		LEFT JOIN sensor_name_history snh
			ON snh.sensor_id = s.sensor_id AND snh.valid_to IS NULL
		WHERE s.sensor_id = ANY($1::bigint[])
		ORDER BY s.sensor_id
	`, sensorIDs)
	if err != nil {
		return nil, fmt.Errorf("query sensors: %w", err)
	}
	defer rows.Close()

	var out []querySensor
	for rows.Next() {
		var qs querySensor
		if err := rows.Scan(&qs.SensorID, &qs.BoardID, &qs.BoardName, &qs.Name, &qs.SensorType, &qs.Unit); err != nil {
			return nil, fmt.Errorf("scan query sensor: %w", err)
		}
		out = append(out, qs)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate query sensors: %w", err)
	}
	return out, nil
}

// ExistingRegionIDs returns the subset of regionIDs that exist in the region table.
func (r *Repository) ExistingRegionIDs(ctx context.Context, regionIDs []int64) ([]int64, error) {
	if len(regionIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `SELECT region_id FROM region WHERE region_id = ANY($1::bigint[]) ORDER BY region_id`, regionIDs)
	if err != nil {
		return nil, fmt.Errorf("existing region ids: %w", err)
	}
	defer rows.Close()
	return scanInt64Slice(rows, "region id")
}

// ExistingBoardIDs returns the subset of boardIDs that exist in the board table.
func (r *Repository) ExistingBoardIDs(ctx context.Context, boardIDs []int64) ([]int64, error) {
	if len(boardIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `SELECT board_id FROM board WHERE board_id = ANY($1::bigint[]) ORDER BY board_id`, boardIDs)
	if err != nil {
		return nil, fmt.Errorf("existing board ids: %w", err)
	}
	defer rows.Close()
	return scanInt64Slice(rows, "board id")
}

// ExistingSensorTypes returns the subset of names that exist in sensor_type.
func (r *Repository) ExistingSensorTypes(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `SELECT name FROM sensor_type WHERE name = ANY($1::text[]) ORDER BY name`, names)
	if err != nil {
		return nil, fmt.Errorf("existing sensor types: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan sensor type: %w", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sensor types: %w", err)
	}
	return out, nil
}

// QueryRegionIntervals walks region_parent_history downward from regionIDs over [from, to),
// intersecting history intervals to produce (region_id, valid_from, valid_to, inferred) rows.
// The walk only descends into ownedRegionIDs, so another owner's region and everything
// beneath it is never reached.
func (r *Repository) QueryRegionIntervals(ctx context.Context, regionIDs, ownedRegionIDs []int64, from, to time.Time) ([]regionInterval, error) {
	if len(regionIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		WITH RECURSIVE region_intervals AS (
			SELECT
				r.region_id,
				$2::timestamptz AS valid_from,
				$3::timestamptz AS valid_to,
				FALSE AS inferred,
				ARRAY[r.region_id]::bigint[] AS path
			FROM region r
			WHERE r.region_id = ANY($1::bigint[])

			UNION ALL

			SELECT
				rph.region_id,
				GREATEST(ri.valid_from, rph.valid_from) AS valid_from,
				CASE
					WHEN rph.valid_to IS NULL OR rph.valid_to >= ri.valid_to THEN ri.valid_to
					ELSE rph.valid_to
				END AS valid_to,
				(ri.inferred OR rph.inferred) AS inferred,
				ri.path || rph.region_id
			FROM region_intervals ri
			JOIN region_parent_history rph
			  ON rph.parent_region_id = ri.region_id
			 AND rph.valid_from < ri.valid_to
			 AND (rph.valid_to IS NULL OR rph.valid_to > ri.valid_from)
			 AND rph.region_id = ANY($4::bigint[])
			WHERE NOT (rph.region_id = ANY(ri.path))
			  AND GREATEST(ri.valid_from, rph.valid_from) < CASE
			      WHEN rph.valid_to IS NULL OR rph.valid_to >= ri.valid_to THEN ri.valid_to
			      ELSE rph.valid_to
			  END
		)
		SELECT region_id, valid_from, valid_to, inferred
		FROM region_intervals
		ORDER BY region_id, valid_from, inferred
	`, regionIDs, from, to, ownedRegionIDs)
	if err != nil {
		return nil, fmt.Errorf("query region intervals: %w", err)
	}
	defer rows.Close()

	var out []regionInterval
	for rows.Next() {
		var iv regionInterval
		if err := rows.Scan(&iv.RegionID, &iv.ValidFrom, &iv.ValidTo, &iv.Inferred); err != nil {
			return nil, fmt.Errorf("scan region interval: %w", err)
		}
		out = append(out, iv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate region intervals: %w", err)
	}
	return out, nil
}

// QueryCandidateSensorIDs returns sensor ids matching the optional sensorIDs and boardIDs filters.
func (r *Repository) QueryCandidateSensorIDs(ctx context.Context, sensorIDs, boardIDs []int64) ([]int64, error) {
	query := `SELECT s.sensor_id FROM sensor s WHERE 1=1`
	var args []any
	argIdx := 1
	if len(sensorIDs) > 0 {
		query += fmt.Sprintf(" AND s.sensor_id = ANY($%d::bigint[])", argIdx)
		args = append(args, sensorIDs)
		argIdx++
	}
	if len(boardIDs) > 0 {
		query += fmt.Sprintf(" AND s.board_id = ANY($%d::bigint[])", argIdx)
		args = append(args, boardIDs)
	}
	query += " ORDER BY s.sensor_id"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query candidate sensor ids: %w", err)
	}
	defer rows.Close()
	return scanInt64Slice(rows, "candidate sensor id")
}

// QueryMatchingSensorIDs returns sensor ids that have at least one reading (valid or invalid)
// in [from, to) matching all supplied filters (sensor_ids, board_ids, sensor_types at recorded_at,
// and sensor_reading.region_id inside regions).
func (r *Repository) QueryMatchingSensorIDs(
	ctx context.Context,
	sensorIDs, boardIDs []int64,
	sensorTypes []string,
	regions []regionInterval,
	from, to time.Time,
) ([]int64, error) {
	query := `SELECT DISTINCT s.sensor_id FROM sensor s WHERE 1=1`
	var args []any
	argIdx := 1

	if len(sensorIDs) > 0 {
		query += fmt.Sprintf(" AND s.sensor_id = ANY($%d::bigint[])", argIdx)
		args = append(args, sensorIDs)
		argIdx++
	}
	if len(boardIDs) > 0 {
		query += fmt.Sprintf(" AND s.board_id = ANY($%d::bigint[])", argIdx)
		args = append(args, boardIDs)
		argIdx++
	}

	fromArg := argIdx
	args = append(args, from)
	argIdx++
	toArg := argIdx
	args = append(args, to)
	argIdx++

	query += fmt.Sprintf(`
		AND EXISTS (
			SELECT 1
			FROM sensor_reading sr
			WHERE sr.sensor_id = s.sensor_id
			  AND sr.recorded_at >= $%d
			  AND sr.recorded_at < $%d
	`, fromArg, toArg)

	if len(regions) > 0 {
		clause, rArgs := regionFilterClause("sr", regions, from, to, argIdx)
		query += "\n\t\t\t  AND " + clause + "\n"
		args = append(args, rArgs...)
		argIdx += len(rArgs)
	}

	if len(sensorTypes) > 0 {
		query += fmt.Sprintf(`
			  AND EXISTS (
			      SELECT 1
			      FROM sensor_measure_history smh
			      JOIN sensor_type st ON st.sensor_type_id = smh.sensor_type_id
			      WHERE smh.sensor_id = sr.sensor_id
			        AND smh.valid_from <= sr.recorded_at
			        AND (smh.valid_to IS NULL OR smh.valid_to > sr.recorded_at)
			        AND st.name = ANY($%d::text[])
			  )
		`, argIdx)
		args = append(args, sensorTypes)
	}

	query += "\n\t\t)\n\t\tORDER BY s.sensor_id"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query matching sensor ids: %w", err)
	}
	defer rows.Close()
	return scanInt64Slice(rows, "matching sensor id")
}

// HasInferredMatch reports whether any reading (valid or invalid) in slices matched
// regions only through an inferred region_parent_history row.
func (r *Repository) HasInferredMatch(ctx context.Context, slices []sensorTimeSlice, regions []regionInterval) (bool, error) {
	if len(slices) == 0 || len(regions) == 0 {
		return false, nil
	}
	hasInferred := false
	for _, iv := range regions {
		if iv.Inferred {
			hasInferred = true
			break
		}
	}
	if !hasInferred {
		return false, nil
	}

	sIDs := make([]int64, len(slices))
	sFroms := make([]time.Time, len(slices))
	sTos := make([]time.Time, len(slices))
	for i, sl := range slices {
		sIDs[i] = sl.SensorID
		sFroms[i] = sl.From
		sTos[i] = sl.To
	}

	rIDs, rFroms, rTos := unpackRegionIntervals(regions)
	eIDs, eFroms, eTos := unpackExactRegionIntervals(regions)

	var matched bool
	var err error
	if len(eIDs) == 0 {
		err = r.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM sensor_reading sr
				JOIN unnest($1::bigint[], $2::timestamptz[], $3::timestamptz[]) AS ss(sensor_id, valid_from, valid_to)
				  ON sr.sensor_id = ss.sensor_id
				 AND sr.recorded_at >= ss.valid_from
				 AND sr.recorded_at < ss.valid_to
				WHERE EXISTS (
					SELECT 1
					FROM unnest($4::bigint[], $5::timestamptz[], $6::timestamptz[]) AS ri(region_id, valid_from, valid_to)
					WHERE sr.region_id = ri.region_id
					  AND sr.recorded_at >= ri.valid_from
					  AND sr.recorded_at < ri.valid_to
				)
			)
		`, sIDs, sFroms, sTos, rIDs, rFroms, rTos).Scan(&matched)
	} else {
		err = r.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM sensor_reading sr
				JOIN unnest($1::bigint[], $2::timestamptz[], $3::timestamptz[]) AS ss(sensor_id, valid_from, valid_to)
				  ON sr.sensor_id = ss.sensor_id
				 AND sr.recorded_at >= ss.valid_from
				 AND sr.recorded_at < ss.valid_to
				WHERE EXISTS (
					SELECT 1
					FROM unnest($4::bigint[], $5::timestamptz[], $6::timestamptz[]) AS ri(region_id, valid_from, valid_to)
					WHERE sr.region_id = ri.region_id
					  AND sr.recorded_at >= ri.valid_from
					  AND sr.recorded_at < ri.valid_to
				)
				AND NOT EXISTS (
					SELECT 1
					FROM unnest($7::bigint[], $8::timestamptz[], $9::timestamptz[]) AS ex(region_id, valid_from, valid_to)
					WHERE sr.region_id = ex.region_id
					  AND sr.recorded_at >= ex.valid_from
					  AND sr.recorded_at < ex.valid_to
				)
			)
		`, sIDs, sFroms, sTos, rIDs, rFroms, rTos, eIDs, eFroms, eTos).Scan(&matched)
	}
	if err != nil {
		return false, fmt.Errorf("check inferred placement match: %w", err)
	}
	return matched, nil
}

// QuerySeriesLocationPaths returns, per series index, the distinct reading-time region
// ids (sensor_reading.region_id) across its valid readings in slices (and regions, if
// non-empty). Callers map these ids to paths through the caller's own regions.
func (r *Repository) QuerySeriesLocationPaths(
	ctx context.Context,
	slices []seriesLocationSlice,
	regions []regionInterval,
	from, to time.Time,
) (map[int][]int64, error) {
	if len(slices) == 0 {
		return nil, nil
	}
	idxs := make([]int32, len(slices))
	sIDs := make([]int64, len(slices))
	sFroms := make([]time.Time, len(slices))
	sTos := make([]time.Time, len(slices))
	for i, sl := range slices {
		idxs[i] = int32(sl.SeriesIdx)
		sIDs[i] = sl.SensorID
		sFroms[i] = sl.From
		sTos[i] = sl.To
	}

	args := []any{idxs, sIDs, sFroms, sTos}
	extraWhere := ""
	if len(regions) > 0 {
		clause, rArgs := regionFilterClause("sr", regions, from, to, 5)
		extraWhere = " AND " + clause
		args = append(args, rArgs...)
	}

	query := fmt.Sprintf(`
		SELECT DISTINCT ss.series_idx, sr.region_id
		FROM sensor_reading sr
		JOIN unnest($1::int[], $2::bigint[], $3::timestamptz[], $4::timestamptz[])
		  AS ss(series_idx, sensor_id, valid_from, valid_to)
		  ON sr.sensor_id = ss.sensor_id
		 AND sr.recorded_at >= ss.valid_from
		 AND sr.recorded_at < ss.valid_to
		WHERE sr.valid = TRUE AND sr.region_id IS NOT NULL%s
		ORDER BY ss.series_idx, sr.region_id
	`, extraWhere)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query series location paths: %w", err)
	}
	defer rows.Close()

	out := make(map[int][]int64)
	for rows.Next() {
		var idx int
		var regionID int64
		if err := rows.Scan(&idx, &regionID); err != nil {
			return nil, fmt.Errorf("scan series location region: %w", err)
		}
		out[idx] = append(out[idx], regionID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate series location regions: %w", err)
	}
	return out, nil
}

// VisibleSensorTypeNames returns the names in names that userID can see: a sensor type
// the caller's visible, non-hidden sensors have now or within their history window,
// including sensors reached only through a household location share (M17-05).
// Types only other owners' sensors have are absent, as if no sensor had them.
func (r *Repository) VisibleSensorTypeNames(ctx context.Context, userID int64, names []string) ([]string, error) {
	if userID == 0 || len(names) == 0 {
		return nil, nil
	}
	visibleBoards, err := r.ListVisibleBoards(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("visible sensor type names: %w", err)
	}
	locationSensors, err := r.ListVisibleSensors(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("visible sensor type names: %w", err)
	}
	if len(visibleBoards) == 0 && len(locationSensors) == 0 {
		return nil, nil
	}
	hidden, err := r.HiddenSensorIDs(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("visible sensor type names: %w", err)
	}
	boardIDs := make([]int64, 0, len(visibleBoards))
	historyFrom := make([]*time.Time, 0, len(visibleBoards))
	for id, board := range visibleBoards {
		boardIDs = append(boardIDs, id)
		if board.HistoryFrom.IsZero() {
			historyFrom = append(historyFrom, nil)
		} else {
			from := board.HistoryFrom
			historyFrom = append(historyFrom, &from)
		}
	}
	locSensorIDs := make([]int64, 0, len(locationSensors))
	locFroms := make([]*time.Time, 0, len(locationSensors))
	locTos := make([]*time.Time, 0, len(locationSensors))
	for id, sensor := range locationSensors {
		locSensorIDs = append(locSensorIDs, id)
		var fromPtr, toPtr *time.Time
		if sensor.Limit != nil {
			if !sensor.Limit.From.IsZero() {
				from := sensor.Limit.From
				fromPtr = &from
			}
			if sensor.Limit.To != nil {
				to := *sensor.Limit.To
				toPtr = &to
			}
		}
		locFroms = append(locFroms, fromPtr)
		locTos = append(locTos, toPtr)
	}
	hiddenIDs := make([]int64, 0, len(hidden))
	for id := range hidden {
		hiddenIDs = append(hiddenIDs, id)
	}
	rows, err := r.db.Query(ctx, `
		SELECT name FROM (
			SELECT DISTINCT st.name
			FROM sensor s
			JOIN unnest($1::bigint[], $2::timestamptz[]) AS vb(board_id, history_from)
			  ON vb.board_id = s.board_id
			JOIN sensor_type st ON st.name = ANY($3::text[])
			WHERE NOT (s.sensor_id = ANY($4::bigint[]))
			  AND (
				st.sensor_type_id = s.sensor_type_id
				OR EXISTS (
					SELECT 1
					FROM sensor_measure_history smh
					WHERE smh.sensor_id = s.sensor_id
					  AND smh.sensor_type_id = st.sensor_type_id
					  AND (vb.history_from IS NULL OR smh.valid_to IS NULL OR smh.valid_to > vb.history_from)
				)
			  )
			UNION
			SELECT DISTINCT st.name
			FROM sensor s
			JOIN unnest($5::bigint[], $6::timestamptz[], $7::timestamptz[])
			  AS ls(sensor_id, from_t, to_t) ON ls.sensor_id = s.sensor_id
			JOIN sensor_type st ON st.name = ANY($3::text[])
			WHERE st.sensor_type_id = s.sensor_type_id
			   OR EXISTS (
				SELECT 1
				FROM sensor_measure_history smh
				WHERE smh.sensor_id = s.sensor_id
				  AND smh.sensor_type_id = st.sensor_type_id
				  AND (ls.from_t IS NULL OR smh.valid_to IS NULL OR smh.valid_to > ls.from_t)
				  AND (ls.to_t IS NULL OR smh.valid_from < ls.to_t)
			)
		) visible_types
		ORDER BY name
	`, boardIDs, historyFrom, names, hiddenIDs, locSensorIDs, locFroms, locTos)
	if err != nil {
		return nil, fmt.Errorf("visible sensor type names: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan visible sensor type: %w", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate visible sensor types: %w", err)
	}
	return out, nil
}

func scanInt64Slice(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}, label string) ([]int64, error) {
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan %s: %w", label, err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", label, err)
	}
	return out, nil
}

// QueryMeasureIntervals returns sensor_measure_history intervals overlapping
// [from, to) for the given sensors, clamped to [from, to) and ordered by
// sensor_id then valid_from. Clamping avoids scanning '-infinity' into time.Time.
func (r *Repository) QueryMeasureIntervals(ctx context.Context, sensorIDs []int64, from, to time.Time) ([]measureInterval, error) {
	if len(sensorIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT
			h.sensor_id,
			st.name AS sensor_type,
			h.unit,
			GREATEST(h.valid_from, $2::timestamptz) AS valid_from,
			CASE
				WHEN h.valid_to IS NULL OR h.valid_to >= $3::timestamptz THEN $3::timestamptz
				ELSE h.valid_to
			END AS valid_to
		FROM sensor_measure_history h
		JOIN sensor_type st ON st.sensor_type_id = h.sensor_type_id
		WHERE h.sensor_id = ANY($1::bigint[])
		  AND h.valid_from < $3::timestamptz
		  AND (h.valid_to IS NULL OR h.valid_to > $2::timestamptz)
		ORDER BY h.sensor_id, h.valid_from
	`, sensorIDs, from, to)
	if err != nil {
		return nil, fmt.Errorf("query measure intervals: %w", err)
	}
	defer rows.Close()

	var out []measureInterval
	for rows.Next() {
		var iv measureInterval
		if err := rows.Scan(&iv.SensorID, &iv.SensorType, &iv.Unit, &iv.ValidFrom, &iv.ValidTo); err != nil {
			return nil, fmt.Errorf("scan measure interval: %w", err)
		}
		out = append(out, iv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate measure intervals: %w", err)
	}
	return out, nil
}

// CountValidReadings counts valid readings in [from, to), examining at most limit rows.
func (r *Repository) CountValidReadings(ctx context.Context, sensorID int64, from, to time.Time, limit int) (int, error) {
	return r.CountValidReadingsInRegions(ctx, sensorID, from, to, nil, limit)
}

// CountValidReadingsInRegions counts valid readings in [from, to) matching regions (if non-empty), examining at most limit rows.
func (r *Repository) CountValidReadingsInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval, limit int) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	var count int
	var err error
	if len(regions) == 0 {
		err = r.db.QueryRow(ctx, `
			SELECT COUNT(*)
			FROM (
				SELECT 1
				FROM sensor_reading
				WHERE sensor_id = $1
				  AND recorded_at >= $2
				  AND recorded_at < $3
				  AND valid = TRUE
				LIMIT $4
			) capped
		`, sensorID, from, to, limit).Scan(&count)
	} else {
		clause, rArgs := regionFilterClause("sr", regions, from, to, 5)
		args := append([]any{sensorID, from, to, limit}, rArgs...)
		err = r.db.QueryRow(ctx, fmt.Sprintf(`
			SELECT COUNT(*)
			FROM (
				SELECT 1
				FROM sensor_reading sr
				WHERE sr.sensor_id = $1
				  AND sr.recorded_at >= $2
				  AND sr.recorded_at < $3
				  AND sr.valid = TRUE
				  AND %s
				LIMIT $4
			) capped
		`, clause), args...).Scan(&count)
	}
	if err != nil {
		return 0, fmt.Errorf("count valid readings for sensor %d: %w", sensorID, err)
	}
	return count, nil
}

// CountInvalidReadings counts readings with valid = FALSE in [from, to).
func (r *Repository) CountInvalidReadings(ctx context.Context, sensorID int64, from, to time.Time) (uint32, error) {
	return r.CountInvalidReadingsInRegions(ctx, sensorID, from, to, nil)
}

// CountInvalidReadingsInRegions counts invalid readings in [from, to) matching regions (if non-empty).
func (r *Repository) CountInvalidReadingsInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval) (uint32, error) {
	var count int64
	var err error
	if len(regions) == 0 {
		err = r.db.QueryRow(ctx, `
			SELECT COUNT(*)
			FROM sensor_reading
			WHERE sensor_id = $1
			  AND recorded_at >= $2
			  AND recorded_at < $3
			  AND valid = FALSE
		`, sensorID, from, to).Scan(&count)
	} else {
		clause, rArgs := regionFilterClause("sr", regions, from, to, 4)
		args := append([]any{sensorID, from, to}, rArgs...)
		err = r.db.QueryRow(ctx, fmt.Sprintf(`
			SELECT COUNT(*)
			FROM sensor_reading sr
			WHERE sr.sensor_id = $1
			  AND sr.recorded_at >= $2
			  AND sr.recorded_at < $3
			  AND sr.valid = FALSE
			  AND %s
		`, clause), args...).Scan(&count)
	}
	if err != nil {
		return 0, fmt.Errorf("count invalid readings for sensor %d: %w", sensorID, err)
	}
	return uint32(count), nil
}

// LatestReadingAtInRegions returns the latest recorded_at of any reading of
// sensorID in [from, to) matching regions (if non-empty), or nil when none.
func (r *Repository) LatestReadingAtInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval) (*time.Time, error) {
	var at *time.Time
	var err error
	if len(regions) == 0 {
		err = r.db.QueryRow(ctx, `
			SELECT MAX(recorded_at)
			FROM sensor_reading
			WHERE sensor_id = $1
			  AND recorded_at >= $2
			  AND recorded_at < $3
		`, sensorID, from, to).Scan(&at)
	} else {
		clause, rArgs := regionFilterClause("sr", regions, from, to, 4)
		args := append([]any{sensorID, from, to}, rArgs...)
		err = r.db.QueryRow(ctx, fmt.Sprintf(`
			SELECT MAX(sr.recorded_at)
			FROM sensor_reading sr
			WHERE sr.sensor_id = $1
			  AND sr.recorded_at >= $2
			  AND sr.recorded_at < $3
			  AND %s
		`, clause), args...).Scan(&at)
	}
	if err != nil {
		return nil, fmt.Errorf("latest reading for sensor %d: %w", sensorID, err)
	}
	return at, nil
}

// RawReadings returns valid readings in [from, to), ascending by recorded_at.
func (r *Repository) RawReadings(ctx context.Context, sensorID int64, from, to time.Time) ([]ReadingPoint, error) {
	return r.RawReadingsInRegions(ctx, sensorID, from, to, nil)
}

// RawReadingsInRegions returns valid readings in [from, to) matching regions (if non-empty), ascending by recorded_at.
func (r *Repository) RawReadingsInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval) ([]ReadingPoint, error) {
	var (
		rows interface {
			Next() bool
			Scan(dest ...any) error
			Err() error
			Close()
		}
		err error
	)
	if len(regions) == 0 {
		rows, err = r.db.Query(ctx, `
			SELECT recorded_at, value
			FROM sensor_reading
			WHERE sensor_id = $1
			  AND recorded_at >= $2
			  AND recorded_at < $3
			  AND valid = TRUE
			ORDER BY recorded_at ASC
		`, sensorID, from, to)
	} else {
		clause, rArgs := regionFilterClause("sr", regions, from, to, 4)
		args := append([]any{sensorID, from, to}, rArgs...)
		rows, err = r.db.Query(ctx, fmt.Sprintf(`
			SELECT sr.recorded_at, sr.value
			FROM sensor_reading sr
			WHERE sr.sensor_id = $1
			  AND sr.recorded_at >= $2
			  AND sr.recorded_at < $3
			  AND sr.valid = TRUE
			  AND %s
			ORDER BY sr.recorded_at ASC
		`, clause), args...)
	}
	if err != nil {
		return nil, fmt.Errorf("raw readings for sensor %d: %w", sensorID, err)
	}
	defer rows.Close()

	var out []ReadingPoint
	for rows.Next() {
		var p ReadingPoint
		if err := rows.Scan(&p.RecordedAt, &p.Value); err != nil {
			return nil, fmt.Errorf("scan raw reading for sensor %d: %w", sensorID, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate raw readings for sensor %d: %w", sensorID, err)
	}
	return out, nil
}

// BucketReadings aggregates valid readings in [from, to) into the buckets defined by bounds.
// Empty buckets produce no row.
func (r *Repository) BucketReadings(ctx context.Context, sensorID int64, from, to time.Time, bounds []time.Time) ([]bucketAgg, error) {
	return r.BucketReadingsInRegions(ctx, sensorID, from, to, nil, bounds)
}

// BucketReadingsInRegions aggregates valid readings in [from, to) matching regions (if non-empty)
// into the buckets defined by bounds. Empty buckets produce no row.
func (r *Repository) BucketReadingsInRegions(ctx context.Context, sensorID int64, from, to time.Time, regions []regionInterval, bounds []time.Time) ([]bucketAgg, error) {
	if len(bounds) < 2 {
		return nil, nil
	}
	numBuckets := len(bounds) - 1
	var (
		rows interface {
			Next() bool
			Scan(dest ...any) error
			Err() error
			Close()
		}
		err error
	)
	if len(regions) == 0 {
		rows, err = r.db.Query(ctx, `
			WITH bucketed AS (
				SELECT
					width_bucket(recorded_at, $4::timestamptz[]) - 1 AS bucket_idx,
					value,
					recorded_at
				FROM sensor_reading
				WHERE sensor_id = $1
				  AND recorded_at >= $2
				  AND recorded_at < $3
				  AND valid = TRUE
			),
			filtered AS (
				SELECT bucket_idx, value, recorded_at
				FROM bucketed
				WHERE bucket_idx >= 0 AND bucket_idx < $5
			),
			agg AS (
				SELECT
					bucket_idx,
					AVG(value) AS avg_val,
					MIN(value) AS min_val,
					MAX(value) AS max_val,
					COUNT(*)   AS cnt
				FROM filtered
				GROUP BY bucket_idx
			),
			mins AS (
				SELECT DISTINCT ON (bucket_idx) bucket_idx, recorded_at AS min_time
				FROM filtered
				ORDER BY bucket_idx, value ASC, recorded_at ASC
			),
			maxs AS (
				SELECT DISTINCT ON (bucket_idx) bucket_idx, recorded_at AS max_time
				FROM filtered
				ORDER BY bucket_idx, value DESC, recorded_at ASC
			)
			SELECT
				a.bucket_idx,
				a.avg_val,
				a.min_val,
				mn.min_time,
				a.max_val,
				mx.max_time,
				a.cnt
			FROM agg a
			JOIN mins mn ON mn.bucket_idx = a.bucket_idx
			JOIN maxs mx ON mx.bucket_idx = a.bucket_idx
			ORDER BY a.bucket_idx ASC
		`, sensorID, from, to, bounds, numBuckets)
	} else {
		clause, rArgs := regionFilterClause("sr", regions, from, to, 6)
		args := append([]any{sensorID, from, to, bounds, numBuckets}, rArgs...)
		rows, err = r.db.Query(ctx, fmt.Sprintf(`
			WITH bucketed AS (
				SELECT
					width_bucket(sr.recorded_at, $4::timestamptz[]) - 1 AS bucket_idx,
					sr.value,
					sr.recorded_at
				FROM sensor_reading sr
				WHERE sr.sensor_id = $1
				  AND sr.recorded_at >= $2
				  AND sr.recorded_at < $3
				  AND sr.valid = TRUE
				  AND %s
			),
			filtered AS (
				SELECT bucket_idx, value, recorded_at
				FROM bucketed
				WHERE bucket_idx >= 0 AND bucket_idx < $5
			),
			agg AS (
				SELECT
					bucket_idx,
					AVG(value) AS avg_val,
					MIN(value) AS min_val,
					MAX(value) AS max_val,
					COUNT(*)   AS cnt
				FROM filtered
				GROUP BY bucket_idx
			),
			mins AS (
				SELECT DISTINCT ON (bucket_idx) bucket_idx, recorded_at AS min_time
				FROM filtered
				ORDER BY bucket_idx, value ASC, recorded_at ASC
			),
			maxs AS (
				SELECT DISTINCT ON (bucket_idx) bucket_idx, recorded_at AS max_time
				FROM filtered
				ORDER BY bucket_idx, value DESC, recorded_at ASC
			)
			SELECT
				a.bucket_idx,
				a.avg_val,
				a.min_val,
				mn.min_time,
				a.max_val,
				mx.max_time,
				a.cnt
			FROM agg a
			JOIN mins mn ON mn.bucket_idx = a.bucket_idx
			JOIN maxs mx ON mx.bucket_idx = a.bucket_idx
			ORDER BY a.bucket_idx ASC
		`, clause), args...)
	}
	if err != nil {
		return nil, fmt.Errorf("bucket readings for sensor %d: %w", sensorID, err)
	}
	defer rows.Close()

	var out []bucketAgg
	for rows.Next() {
		var b bucketAgg
		var count int64
		if err := rows.Scan(&b.Index, &b.Avg, &b.Min, &b.MinTime, &b.Max, &b.MaxTime, &count); err != nil {
			return nil, fmt.Errorf("scan bucket reading for sensor %d: %w", sensorID, err)
		}
		b.Count = uint32(count)
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bucket readings for sensor %d: %w", sensorID, err)
	}
	return out, nil
}
