package main

import (
	"context"
	"fmt"
	"time"
)

// querySensor is the per-sensor metadata a reading query labels its series with.
type querySensor struct {
	SensorID   int64
	BoardID    int64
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

// bucketAgg is one non-empty bucket: its index into the bounds slice and its aggregates.
type bucketAgg struct {
	Index int
	Avg   float64
	Min   float64
	Max   float64
	Count uint32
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
			COALESCE(snh.name, s.name) AS name,
			st.name                    AS sensor_type,
			s.unit
		FROM sensor s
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
		if err := rows.Scan(&qs.SensorID, &qs.BoardID, &qs.Name, &qs.SensorType, &qs.Unit); err != nil {
			return nil, fmt.Errorf("scan query sensor: %w", err)
		}
		out = append(out, qs)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate query sensors: %w", err)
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
	if limit <= 0 {
		return 0, nil
	}
	var count int
	err := r.db.QueryRow(ctx, `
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
	if err != nil {
		return 0, fmt.Errorf("count valid readings for sensor %d: %w", sensorID, err)
	}
	return count, nil
}

// CountInvalidReadings counts readings with valid = FALSE in [from, to).
func (r *Repository) CountInvalidReadings(ctx context.Context, sensorID int64, from, to time.Time) (uint32, error) {
	var count int64
	err := r.db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM sensor_reading
		WHERE sensor_id = $1
		  AND recorded_at >= $2
		  AND recorded_at < $3
		  AND valid = FALSE
	`, sensorID, from, to).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count invalid readings for sensor %d: %w", sensorID, err)
	}
	return uint32(count), nil
}

// RawReadings returns valid readings in [from, to), ascending by recorded_at.
func (r *Repository) RawReadings(ctx context.Context, sensorID int64, from, to time.Time) ([]ReadingPoint, error) {
	rows, err := r.db.Query(ctx, `
		SELECT recorded_at, value
		FROM sensor_reading
		WHERE sensor_id = $1
		  AND recorded_at >= $2
		  AND recorded_at < $3
		  AND valid = TRUE
		ORDER BY recorded_at ASC
	`, sensorID, from, to)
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
	if len(bounds) < 2 {
		return nil, nil
	}
	numBuckets := len(bounds) - 1
	rows, err := r.db.Query(ctx, `
		SELECT
			bucket_idx,
			AVG(value),
			MIN(value),
			MAX(value),
			COUNT(*)
		FROM (
			SELECT
				width_bucket(recorded_at, $4::timestamptz[]) - 1 AS bucket_idx,
				value
			FROM sensor_reading
			WHERE sensor_id = $1
			  AND recorded_at >= $2
			  AND recorded_at < $3
			  AND valid = TRUE
		) bucketed
		WHERE bucket_idx >= 0 AND bucket_idx < $5
		GROUP BY bucket_idx
		ORDER BY bucket_idx ASC
	`, sensorID, from, to, bounds, numBuckets)
	if err != nil {
		return nil, fmt.Errorf("bucket readings for sensor %d: %w", sensorID, err)
	}
	defer rows.Close()

	var out []bucketAgg
	for rows.Next() {
		var b bucketAgg
		var count int64
		if err := rows.Scan(&b.Index, &b.Avg, &b.Min, &b.Max, &count); err != nil {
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
