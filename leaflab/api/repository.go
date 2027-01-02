package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/leaflab/enrolment"
	"google.golang.org/protobuf/encoding/protojson"
)

// historyPointCap is the maximum number of plottable points GetSensorReadingHistory
// will return in a single response (FR9). Sent back on every response via
// point_cap so the UI never hardcodes this value.
const historyPointCap = 15000

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// InsertDeviceConfigNextVersion assigns the next version for the board and
// inserts the pending config row (see desiredstate.InsertConfig).
//
// resetSensorIDs is NFR4's "Reset" case: the sensor_ids this push's caller
// actually named (configcompose.TouchedSensorIDs against req.Sensors), each
// reset to corrective_push_attempts = 0 / corrective_push_outstanding_version
// = NULL in the same transaction as the version insert -- an explicit,
// caller-driven push for a sensor re-arms FR9's auto-convergence for it,
// same as a fresh FR4 rename does (RenameSensor). Empty/nil is a no-op
// (ordinary pushes that don't correspond to any known sensor touch
// nothing).
func (r *Repository) InsertDeviceConfigNextVersion(ctx context.Context, boardID int64, configJSON []byte, resetSensorIDs []int64, changes []configcompose.DesiredChange, retireSensorIDs []int64) (int64, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin device config tx for board %d: %w", boardID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	version, err := desiredstate.InsertConfig(ctx, tx, boardID, configJSON, 0)
	if err != nil {
		return 0, err
	}

	// Retiring first: it closes changes aimed at the retired sensor's position.
	if err := desiredstate.Retire(ctx, tx, retireSensorIDs); err != nil {
		return 0, err
	}
	if err := desiredstate.RecordChanges(ctx, tx, boardID, changes); err != nil {
		return 0, err
	}
	if err := desiredstate.MarkOpenSent(ctx, tx, boardID, version); err != nil {
		return 0, err
	}

	if len(resetSensorIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE sensor
			SET corrective_push_attempts = 0, corrective_push_outstanding_version = NULL
			WHERE sensor_id = ANY($1)
		`, resetSensorIDs); err != nil {
			return 0, fmt.Errorf("reset corrective push state for board %d: %w", boardID, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit device config tx for board %d: %w", boardID, err)
	}
	return version, nil
}

// ListOpenChanges returns the board's unrejected owner changes.
func (r *Repository) ListOpenChanges(ctx context.Context, boardID int64) ([]configcompose.DesiredChange, error) {
	return desiredstate.OpenChanges(ctx, r.db, boardID)
}

// ListHoldStates returns which of the board's sensors hold their name and hardware.
func (r *Repository) ListHoldStates(ctx context.Context, boardID int64) (map[int64]configcompose.HoldState, error) {
	return desiredstate.HoldStates(ctx, r.db, boardID)
}

// GetLatestAcceptedConfig returns the highest-version accepted config for a board.
// Returns nil, nil if no accepted config exists.
func (r *Repository) GetLatestAcceptedConfig(ctx context.Context, deviceID string) (*configpb.DeviceConfig, error) {
	var jsonBytes []byte
	err := r.db.QueryRow(ctx, `
		SELECT dc.config_json
		FROM device_config dc
		JOIN board b ON b.board_id = dc.board_id
		WHERE b.device_id = $1
		  AND dc.accepted = TRUE
		ORDER BY dc.version DESC
		LIMIT 1
	`, deviceID).Scan(&jsonBytes)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get latest config for %s: %w", deviceID, err)
	}

	var cfg configpb.DeviceConfig
	if err := protojson.Unmarshal(jsonBytes, &cfg); err != nil {
		return nil, fmt.Errorf("unmarshal stored config for %s: %w", deviceID, err)
	}
	return &cfg, nil
}

// ListBoards returns all known boards.
func (r *Repository) ListBoards(ctx context.Context) ([]BoardRow, error) {
	rows, err := r.db.Query(ctx, `SELECT board_id, device_id FROM board ORDER BY board_id`)
	if err != nil {
		return nil, fmt.Errorf("list boards: %w", err)
	}
	defer rows.Close()

	var boards []BoardRow
	for rows.Next() {
		var b BoardRow
		if err := rows.Scan(&b.BoardID, &b.DeviceID); err != nil {
			return nil, fmt.Errorf("scan board: %w", err)
		}
		boards = append(boards, b)
	}
	return boards, rows.Err()
}

type BoardRow struct {
	BoardID  int64
	DeviceID string
}

// ListBoardsWithState returns every board, unfiltered by owner, along with the
// most recent recorded_at across all of its sensors' readings, plus M2's
// read-side ownership fields (#1765: BoardName, Owner). The caller
// (server.go's ListBoardsWithState) limits this to the caller's own boards.
// LastReadingAt is nil when the board has no readings at all —
// including boards with zero sensors.
//
// Reads the reporting-state half from v_board_last_reading rather than
// joining board/sensor/sensor_reading directly: sensor_reading is a
// TimescaleDB hypertable with no upper bound on size, and a plain
// MAX(sr.recorded_at) GROUP BY join scans every reading ever recorded on
// every call. The view resolves each sensor's latest reading via a LATERAL
// ORDER BY ... LIMIT 1, which idx_sensor_reading_sensor_id(sensor_id,
// recorded_at DESC) answers in O(1) per sensor instead of O(total readings).
// The ownership half is added as two LEFT JOINs on top of that view's
// result, both single-row-per-board lookups keyed on indexed columns
// (idx_board_owner_history_current's partial UNIQUE(board_id) WHERE
// valid_to IS NULL, and leaflab_user's primary key) — this does not turn the
// query back into an unbounded scan.
//
// Deliberately does not read board.last_seen_at or sensor.last_seen_at (see
// #1497): neither is bumped by readings, so neither is a liveness signal.
// Deliberately does not filter on sensor_reading.valid: this answers "is data
// arriving", not "is the data good".
func (r *Repository) ListBoardsWithState(ctx context.Context) ([]BoardWithReadingRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT
			v.board_id, v.device_id, v.last_reading_at,
			b.name,
			boh.leaflab_user_id, u.display_name, u.preferred_username, u.email,
			brh.region_id, COALESCE(br.name, ''),
			GREATEST(b.last_seen_at, v.last_reading_at)
		FROM v_board_last_reading v
		JOIN board b ON b.board_id = v.board_id
		LEFT JOIN board_owner_history boh ON boh.board_id = v.board_id AND boh.valid_to IS NULL
		LEFT JOIN leaflab_user u ON u.leaflab_user_id = boh.leaflab_user_id
		LEFT JOIN board_region_history brh ON brh.board_id = v.board_id AND brh.valid_to IS NULL
		LEFT JOIN region br ON br.region_id = brh.region_id
		ORDER BY v.board_id
	`)
	if err != nil {
		return nil, fmt.Errorf("list boards with state: %w", err)
	}
	defer rows.Close()

	var boards []BoardWithReadingRow
	for rows.Next() {
		var (
			b                 BoardWithReadingRow
			ownerID           *int64
			displayName       *string
			preferredUsername *string
			email             *string
		)
		if err := rows.Scan(&b.BoardID, &b.DeviceID, &b.LastReadingAt, &b.BoardName,
			&ownerID, &displayName, &preferredUsername, &email,
			&b.RecordedRegionID, &b.RecordedRegionName, &b.LastHeardAt); err != nil {
			return nil, fmt.Errorf("scan board with state: %w", err)
		}
		b.Owner = ownerRowFromScan(ownerID, displayName, preferredUsername, email)
		boards = append(boards, b)
	}
	return boards, rows.Err()
}

// BoardWithReadingRow is one board plus the max recorded_at across all of its
// sensors' readings, plus M2's read-side ownership fields (#1765). BoardName
// is nil when the board has no name (FR3 — caller falls back to DeviceID).
// Owner is nil when the board is unowned — never a sentinel user id.
// LastReadingAt is nil when the board has no readings.
//
// M3 additions (#2318, FR12): the board's current recorded region (FR10),
// read from the open board_region_history row (#2315's read shape).
// RecordedRegionID is nil when the board has no recorded region -- the
// absence of an open row, never a sentinel region id -- and
// RecordedRegionName is empty in that case.
type BoardWithReadingRow struct {
	BoardID       int64
	DeviceID      string
	LastReadingAt *time.Time
	BoardName     *string
	Owner         *OwnerRow

	RecordedRegionID   *int64
	RecordedRegionName string
	// LastHeardAt is the later of the board's last message and last reading.
	LastHeardAt *time.Time
}

// OwnerRow is the repository-side projection of a board's current owner,
// joined from board_owner_history (via its open-interval predicate) and
// leaflab_user. Mirrors api.proto's LeafLabUser message but never carries
// oidc_sub (NFR5) — server.go's ownerToProto is the only place this is
// turned into wire content.
type OwnerRow struct {
	LeafLabUserID     int64
	DisplayName       string
	PreferredUsername string
	Email             string
}

// ownerRowFromScan builds an *OwnerRow from a LEFT JOIN board_owner_history/
// leaflab_user scan, or nil when ownerID is nil (no open ownership row --
// the board is unowned). display_name/preferred_username/email are
// nullable columns on leaflab_user (013_ownership.up.sql); a NULL scans to
// the wire-safe "" rather than propagating a nil into the response.
func ownerRowFromScan(ownerID *int64, displayName, preferredUsername, email *string) *OwnerRow {
	if ownerID == nil {
		return nil
	}
	o := &OwnerRow{LeafLabUserID: *ownerID}
	if displayName != nil {
		o.DisplayName = *displayName
	}
	if preferredUsername != nil {
		o.PreferredUsername = *preferredUsername
	}
	if email != nil {
		o.Email = *email
	}
	return o
}

// GetBoardIdentity returns a board's identity plus M2's read-side ownership
// fields (#1765: BoardName, Owner), or pgx.ErrNoRows (unwrapped, so callers
// can errors.Is against it directly) when board_id is unknown.
func (r *Repository) GetBoardIdentity(ctx context.Context, boardID int64) (BoardIdentity, error) {
	var (
		bi                BoardIdentity
		ownerID           *int64
		displayName       *string
		preferredUsername *string
		email             *string
		recordedRegionID  *int64
	)
	err := r.db.QueryRow(ctx, `
		SELECT
			b.device_id, b.name,
			boh.leaflab_user_id, u.display_name, u.preferred_username, u.email,
			brh.region_id, COALESCE(br.name, ''), b.last_seen_at
		FROM board b
		LEFT JOIN board_owner_history boh ON boh.board_id = b.board_id AND boh.valid_to IS NULL
		LEFT JOIN leaflab_user u ON u.leaflab_user_id = boh.leaflab_user_id
		LEFT JOIN board_region_history brh ON brh.board_id = b.board_id AND brh.valid_to IS NULL
		LEFT JOIN region br ON br.region_id = brh.region_id
		WHERE b.board_id = $1
	`, boardID).Scan(&bi.DeviceID, &bi.BoardName, &ownerID, &displayName, &preferredUsername, &email,
		&recordedRegionID, &bi.RecordedRegionName, &bi.LastSeenAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BoardIdentity{}, err
		}
		return BoardIdentity{}, fmt.Errorf("get board identity for %d: %w", boardID, err)
	}
	bi.Owner = ownerRowFromScan(ownerID, displayName, preferredUsername, email)
	bi.RecordedRegionID = recordedRegionID
	return bi, nil
}

// BoardIdentity is a board's device_id plus M2's read-side ownership fields
// (#1765). BoardName is nil when the board has no name (FR3 — caller falls
// back to DeviceID). Owner is nil when the board is unowned.
// M3 additions (#2318, FR12): the board's current recorded region (FR10),
// same read shape and unset-when-absent semantics as
// BoardWithReadingRow's recorded-region fields.
type BoardIdentity struct {
	DeviceID  string
	BoardName *string
	Owner     *OwnerRow

	RecordedRegionID   *int64
	RecordedRegionName string
	// LastSeenAt is when the board last sent a message.
	LastSeenAt *time.Time
}

// ListSensorDetailsForBoard returns every sensor recorded for a board (FR6 —
// no filtering by recency, region, or config membership; a sensor that
// stopped reporting years ago still appears), each with its most recent
// reading when it has one.
//
// Sensor identity comes from v_sensor_current (leaflab/migrate/schema/migrations/
// 012_views.up.sql), which already resolves the sensor_name_history SCD2
// join to the current open row and joins sensor_type — re-deriving that by
// hand here would duplicate logic that already exists. Readings come
// directly from sensor_reading, not the heavier v_sensor_reading_enriched,
// whose device_config/region joins are dead weight here (FR12's region
// display reads the sensor's CURRENT placement straight off
// v_sensor_current, not the reading-level enriched view -- reading
// attribution history is not this screen's concern).
//
// This is one query for the board's sensors plus a LATERAL "most recent
// reading" join per sensor row — not one query per sensor — since boards
// carry on the order of tens of sensors and sensor_reading is a
// TimescaleDB hypertable.
//
// LatestValue/LatestRecordedAt/LatestValid are nil together, only when the
// sensor has never reported a reading. Deliberately does not filter or
// branch on `valid`: the latest reading's valid flag is carried straight
// through as a display property (FR7), not used to hide the reading or to
// derive reporting state (that's reportingState, applied by the caller to
// LatestRecordedAt).
func (r *Repository) ListSensorDetailsForBoard(ctx context.Context, boardID int64) ([]SensorDetailRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT
			sc.sensor_id,
			COALESCE(sc.sensor_name, ''),
			sc.sensor_unit,
			sc.sensor_type_name,
			lr.value,
			lr.recorded_at,
			lr.valid,
			sc.region_id,
			COALESCE(sc.region_name, ''),
			COALESCE(sc.sensor_chip_name, ''),
			s.i2c_address,
			s.mux_path,
			`+sensorRetiredSQL+`,
			`+sensorMissingFromReportSQL+`
		FROM v_sensor_current sc
		JOIN sensor s ON s.sensor_id = sc.sensor_id
		LEFT JOIN LATERAL (
			SELECT sr.value, sr.recorded_at, sr.valid
			FROM sensor_reading sr
			WHERE sr.sensor_id = sc.sensor_id
			ORDER BY sr.recorded_at DESC
			LIMIT 1
		) lr ON TRUE
		WHERE sc.board_id = $1
		ORDER BY sc.sensor_id
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list sensor details for board %d: %w", boardID, err)
	}
	defer rows.Close()

	var sensors []SensorDetailRow
	for rows.Next() {
		var s SensorDetailRow
		var muxPathJSON []byte
		if err := rows.Scan(
			&s.SensorID,
			&s.SensorName,
			&s.Unit,
			&s.SensorTypeName,
			&s.LatestValue,
			&s.LatestRecordedAt,
			&s.LatestValid,
			&s.RegionID,
			&s.RegionName,
			&s.ChipName,
			&s.I2CAddress,
			&muxPathJSON,
			&s.Retired,
			&s.MissingFromReport,
		); err != nil {
			return nil, fmt.Errorf("scan sensor detail: %w", err)
		}
		if s.MuxPath, err = parseMuxPath(muxPathJSON); err != nil {
			return nil, fmt.Errorf("sensor %d: %w", s.SensorID, err)
		}
		sensors = append(sensors, s)
	}
	return sensors, rows.Err()
}

// SensorDetailRow is one sensor plus its most recent reading, if it has
// ever reported one. LatestValue/LatestRecordedAt/LatestValid are nil
// together exactly when the sensor has no readings at all.
//
// M3 additions (#2318, FR12): the sensor's currently-placed region, read
// straight off v_sensor_current (the same source ListSensorRegionsForBoard
// uses for SetBoardRegionResponse's nudge snapshot). RegionID is nil when
// the sensor is unplaced -- the absence of an open sensor_region_history
// row -- and RegionName is empty in that case.
type SensorDetailRow struct {
	SensorID       int64
	SensorName     string
	Unit           string
	SensorTypeName string

	LatestValue      *float64
	LatestRecordedAt *time.Time
	LatestValid      *bool

	RegionID   *int64
	RegionName string

	ChipName   string  // sensor_chip.name; empty when not recorded
	I2CAddress *uint32 // nil when not recorded
	MuxPath    []*configpb.MuxHop

	Retired           bool
	MissingFromReport bool
}

// SensorExists reports whether a sensor with the given ID has ever been registered.
func (r *Repository) SensorExists(ctx context.Context, sensorID int64) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM sensor WHERE sensor_id = $1)
	`, sensorID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check sensor %d exists: %w", sensorID, err)
	}
	return exists, nil
}

// ReadingPoint is a single (recorded_at, value) point from sensor_reading.
type ReadingPoint struct {
	RecordedAt time.Time
	Value      float64
}

// SensorReadingHistory is the result of a bounded, filtered range query
// against sensor_reading for one sensor (FR9, FR10).
type SensorReadingHistory struct {
	// Points, oldest-to-newest, with invalid readings already excluded and
	// the point cap already applied.
	Points []ReadingPoint
	// True when the range held more than historyPointCap plottable points.
	Capped bool
	// The range Points actually spans. Only meaningful when Capped is true.
	CoveredFrom time.Time
	CoveredTo   time.Time
	// Count of invalid (valid = FALSE) readings within [from, to), the full
	// selected range -- not narrowed to the covered (post-cap) range. This is
	// the definition the UI's copy must match: "N invalid readings in the
	// range you selected" rather than "...in the range shown".
	ExcludedInvalidCount uint32
}

// -- M2 ownership/authorization repository methods --------------------------

// GetLeafLabUserIDBySub resolves an OIDC subject claim to a leaflab_user_id.
// Returns (0, false, nil) when no leaflab_user row exists for the subject --
// leaflab-api never creates one (LB1, hard constraint); provisioning stays
// leaflab-ui's exclusive responsibility via upsertLeafLabUser
// (leaflab/ui/handlers_auth.go).
func (r *Repository) GetLeafLabUserIDBySub(ctx context.Context, oidcSub string) (int64, bool, error) {
	var id int64
	err := r.db.QueryRow(ctx, `
		SELECT leaflab_user_id FROM leaflab_user WHERE oidc_sub = $1
	`, oidcSub).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("get leaflab_user by sub: %w", err)
	}
	return id, true, nil
}

// CreateEnrolmentCode stores a hashed one-time code (see package enrolment)
// and returns the plaintext once, with its handle and expiry.
func (r *Repository) CreateEnrolmentCode(ctx context.Context, kind string, issuerUserID int64, boardID *int64) (enrolment.Issued, error) {
	return enrolment.IssueWithID(ctx, r.db, kind, issuerUserID, boardID, time.Now())
}

// EnrolmentCodeRow is one issued code's state. It never carries the code.
type EnrolmentCodeRow struct {
	ExpiresAt      time.Time
	ConsumedAt     *time.Time
	InvalidatedAt  *time.Time
	FailedAttempts int
	// BoardID and DeviceID are the board that used the code, when recorded.
	BoardID  *int64
	DeviceID string
	// IssuerOwnsBoard is whether the issuer currently owns that board.
	IssuerOwnsBoard bool
	// HistoryFrom is the start of the issuer's current ownership of that
	// board; nil when the ownership keeps the full history.
	HistoryFrom   *time.Time
	LastReadingAt *time.Time
}

// GetEnrolmentCode returns found=false for a code the issuer did not issue.
func (r *Repository) GetEnrolmentCode(ctx context.Context, codeID, issuerUserID int64) (EnrolmentCodeRow, bool, error) {
	var row EnrolmentCodeRow
	err := r.db.QueryRow(ctx, `
		SELECT c.expires_at, c.consumed_at, c.invalidated_at, c.failed_attempts,
		       c.enrolled_board_id, COALESCE(b.device_id, ''),
		       boh.leaflab_user_id IS NOT NULL,
		       CASE WHEN boh.full_history THEN NULL ELSE boh.valid_from END,
		       v.last_reading_at
		FROM enrolment_code c
		LEFT JOIN board b ON b.board_id = c.enrolled_board_id
		LEFT JOIN board_owner_history boh ON boh.board_id = c.enrolled_board_id AND boh.valid_to IS NULL
		     AND boh.leaflab_user_id = c.issuer_leaflab_user_id
		LEFT JOIN v_board_last_reading v ON v.board_id = c.enrolled_board_id
		WHERE c.enrolment_code_id = $1 AND c.issuer_leaflab_user_id = $2`, codeID, issuerUserID).Scan(
		&row.ExpiresAt, &row.ConsumedAt, &row.InvalidatedAt, &row.FailedAttempts,
		&row.BoardID, &row.DeviceID, &row.IssuerOwnsBoard, &row.HistoryFrom, &row.LastReadingAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return EnrolmentCodeRow{}, false, nil
	}
	if err != nil {
		return EnrolmentCodeRow{}, false, fmt.Errorf("get enrolment code %d: %w", codeID, err)
	}
	return row, true, nil
}

// GetCurrentBoardOwner returns the leaflab_user_id of a board's current
// owner. owned=false means board_owner_history has no open (valid_to IS
// NULL) row for this board -- the board is unowned, never expressed as a
// NULL owner on an open row (see migration 013_ownership.up.sql). Must read
// via the valid_to IS NULL predicate backed by
// idx_board_owner_history_current.
func (r *Repository) GetCurrentBoardOwner(ctx context.Context, boardID int64) (int64, bool, error) {
	var ownerID int64
	err := r.db.QueryRow(ctx, `
		SELECT leaflab_user_id
		FROM board_owner_history
		WHERE board_id = $1 AND valid_to IS NULL
	`, boardID).Scan(&ownerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("get current owner for board %d: %w", boardID, err)
	}
	return ownerID, true, nil
}

// RenameBoard sets a board's name directly (FR3). A plain current-value
// UPDATE against the board.name column added in migration 016 -- no history
// table, no SCD2 close-and-open. board.name is not an attribution dimension
// for any reading, so it follows region.name's precedent under LB6; this is
// deliberately different from RenameSensor's sensor_name_history SCD2
// extension. Enforces no uniqueness and no format/length restriction here --
// that validation is a decided non-goal for M2 (see the RenameBoard task
// issue), not something this method defers to a caller. Callers are
// responsible for the non-empty check (RenameBoard RPC in server.go) and for
// confirming boardID exists before calling this -- an UPDATE against an
// unknown board_id affects zero rows and returns no error, which is why
// server.go checks existence via GetBoardIdentity first.
func (r *Repository) RenameBoard(ctx context.Context, boardID int64, name string) error {
	if _, err := r.db.Exec(ctx, `UPDATE board SET name = $2 WHERE board_id = $1`, boardID, name); err != nil {
		return fmt.Errorf("rename board %d: %w", boardID, err)
	}
	return nil
}

// HasRole reports whether leaflabUserID currently holds an open (valid_to IS
// NULL) grant of role. Backed by idx_leaflab_user_role_current -- a closed
// grant (valid_to set) does not count, per FR10's "revocation preserves
// history but not access".
func (r *Repository) HasRole(ctx context.Context, leaflabUserID int64, role string) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM leaflab_user_role
			WHERE leaflab_user_id = $1 AND role = $2 AND valid_to IS NULL
		)
	`, leaflabUserID, role).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check role %q for user %d: %w", role, leaflabUserID, err)
	}
	return exists, nil
}

// AnyOpenGrantExists reports whether any user currently holds an open grant
// of role, for any leaflab_user_id. Used by the first-sign-in bootstrap
// (leaflab/ui/handlers_auth.go) to decide whether the newly created user
// should become the first admin.
func (r *Repository) AnyOpenGrantExists(ctx context.Context, role string) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM leaflab_user_role
			WHERE role = $1 AND valid_to IS NULL
		)
	`, role).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check any open grant of role %q: %w", role, err)
	}
	return exists, nil
}

// GrantRole opens a grant of role for leaflabUserID, closing any existing
// open grant of the same role for that same user first (SCD2 close-and-open,
// per AGENTS.md section SCD2). Idempotent in effect: granting a role the
// user already holds closes the old row and opens an equivalent new one
// rather than erroring.
func (r *Repository) GrantRole(ctx context.Context, leaflabUserID int64, role string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin grant role transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE leaflab_user_role SET valid_to = NOW()
		WHERE leaflab_user_id = $1 AND role = $2 AND valid_to IS NULL
	`, leaflabUserID, role); err != nil {
		return fmt.Errorf("close existing grant of role %q for user %d: %w", role, leaflabUserID, err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO leaflab_user_role (leaflab_user_id, role) VALUES ($1, $2)
	`, leaflabUserID, role); err != nil {
		return fmt.Errorf("open grant of role %q for user %d: %w", role, leaflabUserID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit grant role transaction: %w", err)
	}
	return nil
}

// RevokeRole closes leaflabUserID's open grant of role by setting
// valid_to -- it never deletes the row (FR10 requires that revoking a role
// does not erase the fact it was once granted). A no-op (not an error) when
// no open grant exists.
func (r *Repository) RevokeRole(ctx context.Context, leaflabUserID int64, role string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE leaflab_user_role SET valid_to = NOW()
		WHERE leaflab_user_id = $1 AND role = $2 AND valid_to IS NULL
	`, leaflabUserID, role)
	if err != nil {
		return fmt.Errorf("revoke role %q for user %d: %w", role, leaflabUserID, err)
	}
	return nil
}

// ErrSensorNameConflict is returned by RenameSensor when the requested name
// collides with another sensor's name on the same board -- mapped from
// Postgres' 23505 unique-violation on sensor's UNIQUE(board_id, name)
// constraint (001_initial_schema.up.sql).
//
// FR4 (#1770) requires no uniqueness enforcement across sensors on a
// board, but this pre-existing constraint is load-bearing for
// leaflab/processor/repository.go's UpsertSensor: its hardware-address-less
// name-based fallback path does `ON CONFLICT (board_id, name) DO UPDATE`
// to keep re-flashing a board idempotent (no duplicate sensor rows/forked
// reading history on every reboot). Dropping the constraint would either
// break that ON CONFLICT clause outright (Postgres errors on an ON
// CONFLICT target with no matching unique index) or require replacing it
// with a race-prone select-then-write, and leaflab/processor/repository.go
// is outside this task's scope. See leaflab/DATA.md's "Sensor rename
// uniqueness" section for the full reasoning.
//
// The practical effect: FR4's "no uniqueness" holds for every rename
// except the one narrow case of renaming to a name another sensor on the
// *same* board already holds -- that case is refused, surfaced by
// server.go as codes.FailedPrecondition rather than an unhandled 500 or a
// silent no-op.
var ErrSensorNameConflict = errors.New("sensor name already used on this board")

// RenameSensor renames a sensor via the sensor_name_history SCD2 table
// (FR4): closes the currently-open history row and opens a new one with
// name, keeps sensor.name in sync (UpsertSensor's name-based fallback and
// the UNIQUE(board_id, name) constraint both read it -- leaving it stale
// would fork the sensor on the next manifest), and resets the NFR4
// corrective-push retry counters -- all in one transaction, per AGENTS.md
// § SCD2's close-and-open pattern.
//
// The corrective_push_attempts = 0 / corrective_push_outstanding_version =
// NULL reset is required by NFR4 ("auto-retry does not resume on its own
// -- only a fresh legitimate rename or an explicit config push restarts
// the attempt count") and must be atomic with the rename, which is why it
// is a third statement in this same transaction rather than a separate
// repository call.
//
// Never issues a device round trip (LB2) -- this is a pure Postgres write;
// the caller (server.go's RenameSensor RPC) never blocks the response on a
// publish.
func (r *Repository) RenameSensor(ctx context.Context, sensorID int64, name string, retireSensorIDs []int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rename sensor %d tx: %w", sensorID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	var boardID int64
	if err := tx.QueryRow(ctx, `SELECT board_id FROM sensor WHERE sensor_id = $1`, sensorID).Scan(&boardID); err != nil {
		return fmt.Errorf("get board of sensor %d: %w", sensorID, err)
	}
	if err := desiredstate.Retire(ctx, tx, retireSensorIDs); err != nil {
		return err
	}
	// A rename the board has not reported yet keeps its name in use.
	var pending bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sensor_desired_change
			WHERE board_id = $1 AND sensor_id <> $2 AND field = 'name'
			  AND valid_to IS NULL AND accepted_at IS NULL AND value->>'name' = $3
		)
	`, boardID, sensorID, name).Scan(&pending); err != nil {
		return fmt.Errorf("check waiting renames on board %d: %w", boardID, err)
	}
	if pending {
		return ErrSensorNameConflict
	}
	if err := desiredstate.RecordChanges(ctx, tx, boardID, []configcompose.DesiredChange{{
		SensorID: &sensorID, Field: configcompose.FieldName, Value: &configpb.SensorConfig{Name: name},
	}}); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE sensor_name_history SET valid_to = NOW()
		WHERE sensor_id = $1 AND valid_to IS NULL
	`, sensorID); err != nil {
		return fmt.Errorf("close open sensor_name_history row for sensor %d: %w", sensorID, err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO sensor_name_history (sensor_id, name) VALUES ($1, $2)
	`, sensorID, name); err != nil {
		return fmt.Errorf("insert sensor_name_history row for sensor %d: %w", sensorID, err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE sensor
		SET name = $2, corrective_push_attempts = 0, corrective_push_outstanding_version = NULL
		WHERE sensor_id = $1
	`, sensorID, name); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrSensorNameConflict
		}
		return fmt.Errorf("sync sensor.name for sensor %d: %w", sensorID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rename sensor %d tx: %w", sensorID, err)
	}
	return nil
}

// ErrRegionNotFound is returned by PlaceSensor when the requested region_id
// does not exist -- surfaced by server.go's PlaceSensor RPC as
// codes.NotFound, never a raw 500. The FK constraints on sensor.region_id
// and sensor_region_history.region_id would also reject the write, but the
// explicit check inside the placement transaction fails before any row is
// touched and maps cleanly to a user-facing error.
var ErrRegionNotFound = errors.New("region not found")

// ErrSensorNotFound is returned by PlaceSensor when the requested sensor_id
// does not exist. The server-side GetBoardIDForSensor lookup already 404s
// unknown sensors before authorization, so this only fires for a sensor
// that disappears between that check and the write (there is no sensor
// delete path today, so in practice it is unreachable -- it exists so the
// write path itself never silently no-ops).
var ErrSensorNotFound = errors.New("sensor not found")

// PlaceSensor assigns sensorID to regionID (FR7) -- whether or not the
// sensor already had a placement -- or moves it. Sole placement writer
// (NFR4): leaflab-processor's device-config ack path never creates or
// closes a sensor_region_history row and never touches sensor.region_id,
// no matter what region value a DeviceConfig carried on the wire.
//
// SCD2 close-and-open on sensor_region_history plus the sensor.region_id
// mirror update, all in one transaction per AGENTS.md § SCD2 -- a reader
// never sees a sensor whose mirror column and open history row disagree.
// Close-then-insert means a move is recorded as [old region → closed] +
// [new region → open]; a first placement has nothing to close, so the
// UPDATE simply affects zero rows.
//
// Idempotent: placing a sensor into the region it already occupies writes
// nothing at all (no new history row), matching UpsertSensorLabel's
// same-value no-op precedent -- a repeated UI submit must not fabricate a
// placement "move" in the history. The check reads sensor.region_id, the
// mirror every reader (and every reading insert) resolves from.
//
// Never issues a device round trip (LB2) -- this is a pure Postgres write;
// the placement is visible to the next reading insert immediately, not
// after a board reboot or config ack.
func (r *Repository) PlaceSensor(ctx context.Context, sensorID, regionID int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin place sensor %d tx: %w", sensorID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	// The region must exist. Checked inside the transaction rather than
	// trusting the FK to catch it, so an unknown region surfaces as
	// ErrRegionNotFound (codes.NotFound) instead of a raw 23503.
	var regionExists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM region WHERE region_id = $1)
	`, regionID).Scan(&regionExists); err != nil {
		return fmt.Errorf("check region %d exists: %w", regionID, err)
	}
	if !regionExists {
		return ErrRegionNotFound
	}

	// Current mirror value: both the idempotency check and the
	// sensor-must-exist guard (no sensor row -> nothing to place).
	var currentRegion *int64
	if err := tx.QueryRow(ctx, `
		SELECT region_id FROM sensor WHERE sensor_id = $1
	`, sensorID).Scan(&currentRegion); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSensorNotFound
		}
		return fmt.Errorf("read current placement for sensor %d: %w", sensorID, err)
	}
	if currentRegion != nil && *currentRegion == regionID {
		return nil // already placed in regionID -- no write
	}

	// Close any open history row for this sensor (no-op when the sensor had
	// no placement yet).
	if _, err := tx.Exec(ctx, `
		UPDATE sensor_region_history SET valid_to = NOW()
		WHERE sensor_id = $1 AND valid_to IS NULL
	`, sensorID); err != nil {
		return fmt.Errorf("close open sensor_region_history row for sensor %d: %w", sensorID, err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO sensor_region_history (sensor_id, region_id) VALUES ($1, $2)
	`, sensorID, regionID); err != nil {
		return fmt.Errorf("insert sensor_region_history row for sensor %d: %w", sensorID, err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE sensor SET region_id = $2 WHERE sensor_id = $1
	`, sensorID, regionID); err != nil {
		return fmt.Errorf("sync sensor.region_id for sensor %d: %w", sensorID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit place sensor %d tx: %w", sensorID, err)
	}
	return nil
}

// GetBoardIDForSensor resolves a sensor_id to its owning board_id. ok=false
// means no sensor with that ID exists.
func (r *Repository) GetBoardIDForSensor(ctx context.Context, sensorID int64) (int64, bool, error) {
	var boardID int64
	err := r.db.QueryRow(ctx, `
		SELECT board_id FROM sensor WHERE sensor_id = $1
	`, sensorID).Scan(&boardID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("get board for sensor %d: %w", sensorID, err)
	}
	return boardID, true, nil
}

// GetBoardDeviceID returns the device_id of a board.
func (r *Repository) GetBoardDeviceID(ctx context.Context, boardID int64) (string, error) {
	var deviceID string
	if err := r.db.QueryRow(ctx, `SELECT device_id FROM board WHERE board_id = $1`, boardID).Scan(&deviceID); err != nil {
		return "", fmt.Errorf("get device of board %d: %w", boardID, err)
	}
	return deviceID, nil
}

// GetBoardIDForDeviceID resolves a device_id to its board_id without
// creating a row -- unlike the old GetOrCreateBoard, an unknown device_id
// must surface as codes.NotFound to the caller (FR7), not silently register
// a new board. ok=false means no board with that device_id exists.
func (r *Repository) GetBoardIDForDeviceID(ctx context.Context, deviceID string) (int64, bool, error) {
	var boardID int64
	err := r.db.QueryRow(ctx, `
		SELECT board_id FROM board WHERE device_id = $1
	`, deviceID).Scan(&boardID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("get board for device %s: %w", deviceID, err)
	}
	return boardID, true, nil
}

// muxHopJSON mirrors the JSONB shape of sensor.mux_path
// (leaflab/DATA.md § mux_path JSONB Format): [{"muxAddress":...,
// "muxChannel":...}, ...], outer→inner. Kept local to this file rather than
// shared with leaflab/processor's own MuxHop type -- these are two separate
// Go binaries (both package main) with no shared library between them.
type muxHopJSON struct {
	MuxAddress uint32 `json:"muxAddress"`
	MuxChannel uint32 `json:"muxChannel"`
}

func parseMuxPath(raw []byte) ([]*configpb.MuxHop, error) {
	var hops []muxHopJSON
	if err := json.Unmarshal(raw, &hops); err != nil {
		return nil, fmt.Errorf("unmarshal mux_path: %w", err)
	}
	out := make([]*configpb.MuxHop, len(hops))
	for i, h := range hops {
		out[i] = &configpb.MuxHop{MuxAddress: h.MuxAddress, MuxChannel: h.MuxChannel}
	}
	return out, nil
}

// ListSensorInventoryForBoard returns every sensor registered for a board
// (FR8) with the hardware identity and current desired state
// ComposeDesiredSensors needs: current name (from the open
// sensor_name_history row), unit/type, mux_path, i2c_address, and current
// region_id.
//
// One indexed query (idx_sensor_board_id, idx_sensor_name_history_current)
// -- not a per-sensor round trip (NFR3). Sensors with no i2c_address are
// excluded: they predate hardware-address tracking (migration
// 003_sensor_hw_address) and cannot be matched into a SensorConfig entry at
// all, since (mux_path, i2c_address) is the only identity
// ComposeDesiredSensors understands.
func (r *Repository) ListSensorInventoryForBoard(ctx context.Context, boardID int64) ([]configcompose.InventorySensor, error) {
	rows, err := r.db.Query(ctx, `
		SELECT
			s.sensor_id,
			COALESCE(snh.name, s.name),
			s.unit,
			st.name,
			s.mux_path,
			s.i2c_address,
			s.region_id,
			COALESCE(sc.name, ''),
			EXISTS (SELECT 1 FROM sensor_retirement_history h
			        WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL)
		FROM sensor s
		JOIN sensor_type st ON st.sensor_type_id = s.sensor_type_id
		LEFT JOIN sensor_chip sc ON sc.sensor_chip_id = s.sensor_chip_id
		LEFT JOIN sensor_name_history snh
		       ON snh.sensor_id = s.sensor_id
		      AND snh.valid_to IS NULL
		WHERE s.board_id = $1
		  AND s.i2c_address IS NOT NULL
		  -- A sensor displaced from its name is history, not something to send.
		  AND (s.holds_name OR EXISTS (SELECT 1 FROM sensor_retirement_history h
		                               WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL))
		ORDER BY s.sensor_id
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list sensor inventory for board %d: %w", boardID, err)
	}
	defer rows.Close()

	var inventory []configcompose.InventorySensor
	for rows.Next() {
		var (
			inv            configcompose.InventorySensor
			unit           string
			sensorTypeName string
			muxPathJSON    []byte
			i2cAddress     int32
			chipName       string
		)
		if err := rows.Scan(
			&inv.SensorID,
			&inv.Name,
			&unit,
			&sensorTypeName,
			&muxPathJSON,
			&i2cAddress,
			&inv.RegionID,
			&chipName,
			&inv.Retired,
		); err != nil {
			return nil, fmt.Errorf("scan sensor inventory row: %w", err)
		}
		inv.Unit = unit
		inv.ChipType = configcompose.ChipTypeFromName(chipName)
		inv.I2CAddress = uint32(i2cAddress)
		inv.SensorType = sensorTypeFromName(sensorTypeName)

		inv.MuxPath, err = parseMuxPath(muxPathJSON)
		if err != nil {
			return nil, fmt.Errorf("sensor %d: %w", inv.SensorID, err)
		}

		inventory = append(inventory, inv)
	}
	return inventory, rows.Err()
}

// sensorConfigEvidence is one sensor of a board as far as matching accepted
// config entries goes: its current wiring, and every name it has held. Unlike
// the inventory it includes displaced sensors and retired ones whose wiring
// the board has since changed.
type sensorConfigEvidence struct {
	SensorID    int64
	HasWiring   bool // false when the sensor has no I2C address recorded
	Wiring      configcompose.InventorySensor
	CurrentName string
	Names       []string // current and past names
	// PendingNames are names on name and add changes, accepted or not, which
	// the board may have acked without reporting back.
	PendingNames []string
	// WiringHistory is every recorded wiring with a known address, current included.
	WiringHistory []configcompose.InventorySensor
	// WiringUnknown is set when the current wiring or a past period has no recorded address.
	WiringUnknown bool
}

// ListSensorConfigEvidenceForBoard returns evidence for every sensor on boardID.
func (r *Repository) ListSensorConfigEvidenceForBoard(ctx context.Context, boardID int64) ([]sensorConfigEvidence, error) {
	rows, err := r.db.Query(ctx, `
		SELECT
			s.sensor_id,
			s.i2c_address,
			s.mux_path,
			st.name,
			COALESCE(snh.name, s.name),
			ARRAY(SELECT n.name FROM sensor_name_history n WHERE n.sensor_id = s.sensor_id)
		FROM sensor s
		JOIN sensor_type st ON st.sensor_type_id = s.sensor_type_id
		LEFT JOIN sensor_name_history snh
		       ON snh.sensor_id = s.sensor_id
		      AND snh.valid_to IS NULL
		WHERE s.board_id = $1
		ORDER BY s.sensor_id
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list sensor config evidence for board %d: %w", boardID, err)
	}
	defer rows.Close()

	var out []sensorConfigEvidence
	for rows.Next() {
		var (
			ev             sensorConfigEvidence
			i2cAddress     *int32
			muxPathJSON    []byte
			sensorTypeName string
			currentName    string
			historyNames   []string
		)
		if err := rows.Scan(&ev.SensorID, &i2cAddress, &muxPathJSON, &sensorTypeName, &currentName, &historyNames); err != nil {
			return nil, fmt.Errorf("scan sensor config evidence row: %w", err)
		}
		ev.Wiring.SensorID = ev.SensorID
		ev.Wiring.SensorType = sensorTypeFromName(sensorTypeName)
		if i2cAddress != nil {
			ev.HasWiring = true
			ev.Wiring.I2CAddress = uint32(*i2cAddress)
			ev.Wiring.MuxPath, err = parseMuxPath(muxPathJSON)
			if err != nil {
				return nil, fmt.Errorf("sensor %d: %w", ev.SensorID, err)
			}
		}
		ev.CurrentName = currentName
		ev.Names = append(historyNames, currentName)
		ev.WiringUnknown = !ev.HasWiring
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.addSensorWiringHistory(ctx, boardID, out); err != nil {
		return nil, err
	}
	if err := r.addPendingConfigNames(ctx, boardID, out); err != nil {
		return nil, err
	}
	return out, nil
}

// addSensorWiringHistory fills each evidence's WiringHistory and WiringUnknown from sensor_hw_history.
func (r *Repository) addSensorWiringHistory(ctx context.Context, boardID int64, out []sensorConfigEvidence) error {
	rows, err := r.db.Query(ctx, `
		SELECT h.sensor_id, h.i2c_address, h.mux_path
		FROM sensor_hw_history h
		JOIN sensor s ON s.sensor_id = h.sensor_id
		WHERE s.board_id = $1
	`, boardID)
	if err != nil {
		return fmt.Errorf("list sensor wiring history for board %d: %w", boardID, err)
	}
	defer rows.Close()

	byID := make(map[int64]int, len(out))
	for i, ev := range out {
		byID[ev.SensorID] = i
	}
	for rows.Next() {
		var (
			sensorID    int64
			i2cAddress  *int32
			muxPathJSON []byte
		)
		if err := rows.Scan(&sensorID, &i2cAddress, &muxPathJSON); err != nil {
			return fmt.Errorf("scan sensor wiring history row: %w", err)
		}
		i, ok := byID[sensorID]
		if !ok {
			continue
		}
		if i2cAddress == nil {
			out[i].WiringUnknown = true
			continue
		}
		hops, err := parseMuxPath(muxPathJSON)
		if err != nil {
			return fmt.Errorf("sensor %d: %w", sensorID, err)
		}
		out[i].WiringHistory = append(out[i].WiringHistory, configcompose.InventorySensor{
			SensorID: sensorID, I2CAddress: uint32(*i2cAddress), MuxPath: hops,
		})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range out {
		if out[i].HasWiring {
			out[i].WiringHistory = append(out[i].WiringHistory, out[i].Wiring)
		}
	}
	return nil
}

// addPendingConfigNames fills PendingNames from name and add changes on the board. A change
// with no sensor_id is attributed to every sensor whose recorded wiring matches it, or whose
// wiring is not fully recorded.
func (r *Repository) addPendingConfigNames(ctx context.Context, boardID int64, out []sensorConfigEvidence) error {
	rows, err := r.db.Query(ctx, `
		SELECT sensor_id, value::text
		FROM sensor_desired_change
		WHERE board_id = $1 AND field IN ('name', 'add')
	`, boardID)
	if err != nil {
		return fmt.Errorf("list pending name changes for board %d: %w", boardID, err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			sensorID  *int64
			valueJSON string
		)
		if err := rows.Scan(&sensorID, &valueJSON); err != nil {
			return fmt.Errorf("scan pending name change row: %w", err)
		}
		var entry configpb.SensorConfig
		if err := protojson.Unmarshal([]byte(valueJSON), &entry); err != nil {
			return fmt.Errorf("unmarshal pending name change on board %d: %w", boardID, err)
		}
		name := entry.GetName()
		if name == "" {
			continue
		}
		for i := range out {
			if sensorID != nil {
				if out[i].SensorID == *sensorID {
					out[i].PendingNames = append(out[i].PendingNames, name)
				}
				continue
			}
			if out[i].WiringUnknown || wiringHistoryMatches(out[i].WiringHistory, &entry) {
				out[i].PendingNames = append(out[i].PendingNames, name)
			}
		}
	}
	return rows.Err()
}

// wiringHistoryMatches reports whether any recorded wiring of a sensor is the entry's hardware.
func wiringHistoryMatches(history []configcompose.InventorySensor, entry *configpb.SensorConfig) bool {
	for _, w := range history {
		if sameConfigHardware(w, entry) {
			return true
		}
	}
	return false
}

// sensorTypeFromName is the inverse of leaflab/processor's
// sensorTypeNameFromConfig: converts a sensor_type.name DB value back to
// its proto SensorType enum value. Unknown names (should not occur --
// sensor_type is seeded from the same enum, migrations 001/010) map to
// SENSOR_TYPE_UNKNOWN rather than erroring, since an inventory read must
// not fail a config push over an unrecognized lookup-table row.
func sensorTypeFromName(name string) firmwarepb.SensorType {
	v, ok := firmwarepb.SensorType_value["SENSOR_TYPE_"+strings.ToUpper(name)]
	if !ok {
		return firmwarepb.SensorType_SENSOR_TYPE_UNKNOWN
	}
	return firmwarepb.SensorType(v)
}

// GetSensorReadingHistory queries sensor_reading directly (not the enriched
// view -- its per-row dimension joins are pure overhead on a 15,000-row
// result) for one sensor's raw readings in [from, to).
//
// The invalid-reading filter is applied first (in SQL, via `valid = TRUE`),
// then the most-recent-N cap is applied on top of the already-filtered rows,
// per FR9: the cap counts plottable points, not raw rows. Ordering by
// recorded_at DESC and capping at historyPointCap+1 lets a single query both
// fetch the most recent points and detect whether the range held more than
// the cap, without a second round trip; the extra row (if present) is
// dropped before reversing to ascending order for the response.
func (r *Repository) GetSensorReadingHistory(ctx context.Context, sensorID int64, from, to time.Time) (*SensorReadingHistory, error) {
	var invalidCount int64
	err := r.db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM sensor_reading
		WHERE sensor_id = $1
		  AND recorded_at >= $2
		  AND recorded_at < $3
		  AND valid = FALSE
	`, sensorID, from, to).Scan(&invalidCount)
	if err != nil {
		return nil, fmt.Errorf("count invalid readings for sensor %d: %w", sensorID, err)
	}

	rows, err := r.db.Query(ctx, `
		SELECT recorded_at, value
		FROM sensor_reading
		WHERE sensor_id = $1
		  AND recorded_at >= $2
		  AND recorded_at < $3
		  AND valid = TRUE
		ORDER BY recorded_at DESC
		LIMIT $4
	`, sensorID, from, to, historyPointCap+1)
	if err != nil {
		return nil, fmt.Errorf("query readings for sensor %d: %w", sensorID, err)
	}
	defer rows.Close()

	// Newest-first; reversed to ascending below once we know whether the
	// cap was hit.
	var desc []ReadingPoint
	for rows.Next() {
		var p ReadingPoint
		if err := rows.Scan(&p.RecordedAt, &p.Value); err != nil {
			return nil, fmt.Errorf("scan reading for sensor %d: %w", sensorID, err)
		}
		desc = append(desc, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate readings for sensor %d: %w", sensorID, err)
	}

	capped := len(desc) > historyPointCap
	if capped {
		desc = desc[:historyPointCap]
	}

	points := make([]ReadingPoint, len(desc))
	for i, p := range desc {
		points[len(desc)-1-i] = p
	}

	result := &SensorReadingHistory{
		Points:               points,
		Capped:               capped,
		ExcludedInvalidCount: uint32(invalidCount),
	}
	if capped {
		result.CoveredFrom = points[0].RecordedAt
		result.CoveredTo = points[len(points)-1].RecordedAt
	}
	return result, nil
}

// -- M2 admin ownership screen repository methods ----------------------------
// #1777: FR11-FR14's ownership-management data access, wired into
// server.go's ListOwnedBoards/ReassignBoardOwner/ClearBoardOwner/ListUsers
// RPCs. requireAdmin gates all four RPCs before any of these run -- see
// server.go's requireAdmin doc comment.

// OwnedBoardRow is one row of the admin ownership list (FR11): a board's
// identity plus its current owner. Mirrors api.proto's OwnedBoard message.
// Unlike BoardWithReadingRow.Owner, Owner here is never a nil/zero
// placeholder -- ListOwnedBoards only ever returns boards with an open
// board_owner_history row.
type OwnedBoardRow struct {
	BoardID   int64
	DeviceID  string
	BoardName *string
	Owner     OwnerRow
}

// LeafLabUserRow is the repository-side projection of a leaflab_user row
// used to populate the admin reassign picker's candidate list (FR11,
// FR12). Mirrors api.proto's LeafLabUser message but never carries
// oidc_sub (NFR5) -- this struct carries no such field to begin with.
type LeafLabUserRow struct {
	LeafLabUserID     int64
	DisplayName       string
	PreferredUsername string
	Email             string
}

// ListOwnedBoards returns every board with an open board_owner_history row
// (FR11), joined to its owner. Filters on valid_to IS NULL (backed by
// idx_board_owner_history_current); unowned boards are absent from the
// result entirely, never listed with an empty owner -- an INNER JOIN
// through board_owner_history and leaflab_user, unlike GetBoardIdentity's
// LEFT JOIN (which must also represent the unowned case).
func (r *Repository) ListOwnedBoards(ctx context.Context) ([]OwnedBoardRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT
			b.board_id, b.device_id, b.name,
			u.leaflab_user_id, u.display_name, u.preferred_username, u.email
		FROM board b
		JOIN board_owner_history boh ON boh.board_id = b.board_id AND boh.valid_to IS NULL
		JOIN leaflab_user u ON u.leaflab_user_id = boh.leaflab_user_id
		ORDER BY b.board_id
	`)
	if err != nil {
		return nil, fmt.Errorf("list owned boards: %w", err)
	}
	defer rows.Close()

	var result []OwnedBoardRow
	for rows.Next() {
		var (
			row               OwnedBoardRow
			displayName       *string
			preferredUsername *string
			email             *string
		)
		if err := rows.Scan(
			&row.BoardID, &row.DeviceID, &row.BoardName,
			&row.Owner.LeafLabUserID, &displayName, &preferredUsername, &email,
		); err != nil {
			return nil, fmt.Errorf("scan owned board row: %w", err)
		}
		if displayName != nil {
			row.Owner.DisplayName = *displayName
		}
		if preferredUsername != nil {
			row.Owner.PreferredUsername = *preferredUsername
		}
		if email != nil {
			row.Owner.Email = *email
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// ErrNotBoardOwner means the user does not currently own the board.
var ErrNotBoardOwner = errors.New("user is not the board's current owner")

// beginHandover opens an ownership-change transaction holding the board's row
// lock, which approvals, enrolment and credential promotion also take, and
// cancels the firmware queued under the outgoing ownership.
func (r *Repository) beginHandover(ctx context.Context, boardID int64) (pgx.Tx, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin handover of board %d: %w", boardID, err)
	}
	for _, stmt := range []string{
		`SELECT 1 FROM board WHERE board_id = $1 FOR UPDATE`,
		`UPDATE firmware_release_approval SET state = 'cancelled', state_changed_at = NOW()
		 WHERE board_id = $1 AND state = 'pending'`,
		`UPDATE firmware_offer SET superseded_at = NOW()
		 WHERE board_id = $1 AND superseded_at IS NULL`,
	} {
		if _, err := tx.Exec(ctx, stmt, boardID); err != nil {
			_ = tx.Rollback(ctx)
			return nil, fmt.Errorf("handover of board %d: %w", boardID, err)
		}
	}
	if err := desiredstate.ClearPendingChanges(ctx, tx, boardID); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("handover of board %d: %w", boardID, err)
	}
	return tx, nil
}

// ReassignBoardOwner closes boardID's open board_owner_history row and
// opens one for newOwnerUserID, in a single transaction (FR12: SCD2
// close-and-open, AGENTS.md section SCD2) -- never a mutation of the
// existing row's leaflab_user_id, so the prior owner's association survives
// as a closed interval. Callers (server.go's ReassignBoardOwner RPC) are
// responsible for the unowned-board, same-owner, and unknown-user checks
// before calling this.
func (r *Repository) ReassignBoardOwner(ctx context.Context, boardID, newOwnerUserID int64) error {
	tx, err := r.beginHandover(ctx, boardID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE board_owner_history SET valid_to = NOW()
		WHERE board_id = $1 AND valid_to IS NULL
	`, boardID); err != nil {
		return fmt.Errorf("close current ownership for board %d: %w", boardID, err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)
	`, boardID, newOwnerUserID); err != nil {
		return fmt.Errorf("open new ownership for board %d: %w", boardID, err)
	}

	// The previous owner's label does not carry over to the new owner.
	if _, err := tx.Exec(ctx, `UPDATE board SET name = NULL WHERE board_id = $1`, boardID); err != nil {
		return fmt.Errorf("clear board name for board %d: %w", boardID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reassign board owner transaction: %w", err)
	}
	return nil
}

// ClearBoardOwner closes boardID's open board_owner_history row and opens
// none (FR13): SCD2 close, no re-open. After this, the board behaves
// exactly as any other unowned board (FR6) -- open to claim by any
// signed-in user, closed to every other write. Callers (server.go's
// ClearBoardOwner RPC) are responsible for the unowned-board check before
// calling this.
func (r *Repository) ClearBoardOwner(ctx context.Context, boardID int64) error {
	tx, err := r.beginHandover(ctx, boardID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE board_owner_history SET valid_to = NOW()
		WHERE board_id = $1 AND valid_to IS NULL
	`, boardID); err != nil {
		return fmt.Errorf("close current ownership for board %d: %w", boardID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit clear board owner transaction: %w", err)
	}
	return nil
}

// ReleaseBoard ends ownerUserID's ownership of boardID and revokes its device
// credential, so the next credential exchange is refused. ErrNotBoardOwner,
// with nothing changed, when ownerUserID no longer owns the board.
func (r *Repository) ReleaseBoard(ctx context.Context, boardID, ownerUserID int64) error {
	tx, err := r.beginHandover(ctx, boardID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE board_owner_history SET valid_to = NOW()
		WHERE board_id = $1 AND leaflab_user_id = $2 AND valid_to IS NULL
	`, boardID, ownerUserID)
	if err != nil {
		return fmt.Errorf("close ownership of board %d: %w", boardID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotBoardOwner
	}
	if _, err := tx.Exec(ctx, `
		UPDATE device_credential SET valid_to = NOW()
		WHERE board_id = $1 AND valid_to IS NULL
	`, boardID); err != nil {
		return fmt.Errorf("revoke credential of board %d: %w", boardID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit release of board %d: %w", boardID, err)
	}
	return nil
}

// LeafLabUserExists reports whether leaflabUserID names a leaflab_user row
// -- ReassignBoardOwner's unknown-new-owner check (FR12: unknown
// new_owner_leaflab_user_id -> codes.NotFound).
func (r *Repository) LeafLabUserExists(ctx context.Context, leaflabUserID int64) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM leaflab_user WHERE leaflab_user_id = $1)
	`, leaflabUserID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check leaflab_user %d exists: %w", leaflabUserID, err)
	}
	return exists, nil
}

// ListUsers returns every leaflab_user row, the reassign picker's
// candidate list (FR11, FR12). Never returns oidc_sub (NFR5) --
// LeafLabUserRow carries no such field to begin with.
func (r *Repository) ListUsers(ctx context.Context) ([]LeafLabUserRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT leaflab_user_id, display_name, preferred_username, email
		FROM leaflab_user
		ORDER BY leaflab_user_id
	`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var result []LeafLabUserRow
	for rows.Next() {
		var (
			row               LeafLabUserRow
			displayName       *string
			preferredUsername *string
			email             *string
		)
		if err := rows.Scan(&row.LeafLabUserID, &displayName, &preferredUsername, &email); err != nil {
			return nil, fmt.Errorf("scan leaflab user row: %w", err)
		}
		if displayName != nil {
			row.DisplayName = *displayName
		}
		if preferredUsername != nil {
			row.PreferredUsername = *preferredUsername
		}
		if email != nil {
			row.Email = *email
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// -- M3 region lifecycle repository methods ----------------------------------
// CreateRegion/RenameRegion/ReparentRegion back server.go's three region
// lifecycle RPCs (#2312: FR1-FR3, FR5). Region ownership is region's plain
// nullable owner_leaflab_user_id column (013_ownership.up.sql) -- current
// value only, no history table, unlike board ownership's board_owner_history:
// no M3 capability reassigns or transfers a region, so there is no history
// to preserve and the column alone is the whole ownership state (FR1: set at
// creation, never changed afterward; re-parenting does not touch it).

// maxRegionNameLen mirrors region.name's VARCHAR(255) constraint
// (001_initial_schema.up.sql). Postgres counts VARCHAR length in characters,
// not bytes, so the handler-side check must too (utf8 rune count) -- a
// multi-byte name that fits 255 characters is legal, and a byte-count check
// would wrongly reject it.
const maxRegionNameLen = 255

// RegionIdentity is a region's current-value state, the region-lifecycle
// analog of BoardIdentity. OwnerLeaflabUserID is nil when the region
// predates M3's create path (migration 013 added the column nullable;
// pre-existing regions were never assigned an owner, so no caller may write
// one).
// ParentRegionID is nil for a top-level region (the mirror column's NULL is
// meaningful state, mirrored by the open region_parent_history row).
type RegionIdentity struct {
	RegionID           int64
	Name               string
	ParentRegionID     *int64
	OwnerLeaflabUserID *int64
}

// GetRegionIdentity returns a region's current-value state, or
// pgx.ErrNoRows (unwrapped, so callers can errors.Is against it directly)
// when region_id is unknown.
func (r *Repository) GetRegionIdentity(ctx context.Context, regionID int64) (RegionIdentity, error) {
	var (
		ri       RegionIdentity
		parentID *int64
	)
	err := r.db.QueryRow(ctx, `
		SELECT name, parent_region_id, owner_leaflab_user_id
		FROM region
		WHERE region_id = $1
	`, regionID).Scan(&ri.Name, &parentID, &ri.OwnerLeaflabUserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RegionIdentity{}, err
		}
		return RegionIdentity{}, fmt.Errorf("get region identity for %d: %w", regionID, err)
	}
	ri.RegionID = regionID
	ri.ParentRegionID = parentID
	return ri, nil
}

// CreateRegion inserts the region row (owned by ownerUserID from the moment
// it exists -- FR1/NFR2: a new region is never left ownerless) and its
// initial open region_parent_history row, in one transaction: every region
// has at least one open history row from the moment it exists, never only
// from its first re-parent. parentRegionID may be nil (top-level region --
// a recorded NULL parent on the open history row, not an absent row).
//
// No cycle is possible at creation (the new region_id is not yet known to
// any other row), so there is deliberately no cycle check here -- that is
// ReparentRegion's job (FR5). Callers (server.go's CreateRegion RPC) are
// responsible for the non-empty/length name check and the parent-existence
// check before calling this; the parent-region FK is the backstop for a
// parent deleted concurrently after the check (a 23503 that surfaces as a
// plain wrapped error, not a sentinel).
func (r *Repository) CreateRegion(ctx context.Context, name string, parentRegionID *int64, ownerUserID int64) (int64, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin create region tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	var regionID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO region (parent_region_id, name, owner_leaflab_user_id)
		VALUES ($1, $2, $3)
		RETURNING region_id
	`, parentRegionID, name, ownerUserID).Scan(&regionID); err != nil {
		return 0, fmt.Errorf("insert region: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO region_parent_history (region_id, parent_region_id)
		VALUES ($1, $2)
	`, regionID, parentRegionID); err != nil {
		return 0, fmt.Errorf("insert initial region_parent_history row for region %d: %w", regionID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit create region tx: %w", err)
	}
	return regionID, nil
}

// RenameRegion sets a region's name directly (FR2). A plain current-value
// UPDATE against region.name -- no history table: region.name is not an
// attribution dimension for any reading (names are resolved at read time
// from the current tree; past readings roll up under the region's
// history-resolved ancestor chain, never its name), so it follows
// board.name's precedent under LB6. This is deliberately different from
// RenameSensor's sensor_name_history SCD2 extension. Enforces no uniqueness
// and no format restriction here; callers are responsible for the non-empty
// and 255-character checks (CreateRegion/RenameRegion RPCs in server.go)
// and for confirming regionID exists first -- an UPDATE against an unknown
// region_id affects zero rows and returns no error.
func (r *Repository) RenameRegion(ctx context.Context, regionID int64, name string) error {
	if _, err := r.db.Exec(ctx, `UPDATE region SET name = $2 WHERE region_id = $1`, regionID, name); err != nil {
		return fmt.Errorf("rename region %d: %w", regionID, err)
	}
	return nil
}

// ReparentRegion changes a region's parent (FR3): plain SCD2 close-and-open
// on region_parent_history -- close the currently-open row, open a new one
// for the new parent -- plus the mirror-column UPDATE on
// region.parent_region_id, all in one transaction (per AGENTS.md section
// SCD2's close-and-open pattern; the mirror column and the history must
// never be observable out of sync). No immutability trigger: the API is the
// only writer of both, and migration 017 is deliberately trigger-free.
//
// newParentRegionID may be nil (top-level: the open row records a NULL
// parent -- recorded state, not an absence). Descendant rows are untouched:
// every descendant's parent_region_id already points at its own immediate
// parent, so a subtree relocates atomically by construction (FR3).
// Callers (server.go's ReparentRegion RPC) are responsible for the
// existence, authorization, and cycle checks (FR5) before calling this --
// this method performs the close-and-open plus mirror update
// unconditionally. Re-parenting never touches region.owner_leaflab_user_id.
func (r *Repository) ReparentRegion(ctx context.Context, regionID int64, newParentRegionID *int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reparent region %d tx: %w", regionID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	if _, err := tx.Exec(ctx, `
		UPDATE region_parent_history SET valid_to = NOW()
		WHERE region_id = $1 AND valid_to IS NULL
	`, regionID); err != nil {
		return fmt.Errorf("close open region_parent_history row for region %d: %w", regionID, err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO region_parent_history (region_id, parent_region_id)
		VALUES ($1, $2)
	`, regionID, newParentRegionID); err != nil {
		return fmt.Errorf("open region_parent_history row for region %d: %w", regionID, err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE region SET parent_region_id = $2 WHERE region_id = $1
	`, regionID, newParentRegionID); err != nil {
		return fmt.Errorf("sync region.parent_region_id for region %d: %w", regionID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reparent region %d tx: %w", regionID, err)
	}
	return nil
}

// reparentCycleDepthCap bounds the ancestor walk in ReparentCreatesCycle.
// FR3 allows unbounded nesting depth, so no legitimate tree reaches this;
// the cap only guarantees termination if corrupt data ever contained a
// parent-pointer cycle despite FR5's rejection (the CTE would otherwise
// walk it forever).
const reparentCycleDepthCap = 10000

// ReparentCreatesCycle reports whether re-parenting regionID under
// newParentRegionID would create a cycle (FR5): that is, whether
// newParentRegionID is regionID itself or any of regionID's descendants --
// equivalently, whether walking the current tree upward from
// newParentRegionID reaches regionID. The walk reads the current mirror
// column (region.parent_region_id), which every write path keeps in sync
// with the open history row; walking the open history rows would be
// equivalent but no safer, and region's existing parent-pointer index
// (idx_region_parent_region_id) answers each hop.
//
// One recursive CTE, one round trip -- not a Go-side loop of per-hop queries
// (FR3 allows unbounded depth; the CTE's depth guard reparentCycleDepthCap
// exists only to terminate on corrupt data). Callers map true to
// codes.FailedPrecondition (ReparentRegion RPC in server.go).
func (r *Repository) ReparentCreatesCycle(ctx context.Context, regionID, newParentRegionID int64) (bool, error) {
	var createsCycle bool
	err := r.db.QueryRow(ctx, `
		WITH RECURSIVE walk AS (
			SELECT region_id, parent_region_id, 0 AS depth
			FROM region
			WHERE region_id = $2
			UNION ALL
			SELECT r.region_id, r.parent_region_id, w.depth + 1
			FROM region r
			JOIN walk w ON r.region_id = w.parent_region_id
			WHERE w.depth < $3
		)
		SELECT EXISTS(SELECT 1 FROM walk WHERE region_id = $1)
	`, regionID, newParentRegionID, reparentCycleDepthCap).Scan(&createsCycle)
	if err != nil {
		return false, fmt.Errorf("walk ancestors from region %d for cycle check against region %d: %w", newParentRegionID, regionID, err)
	}
	return createsCycle, nil
}

// -- M3 board recorded region (FR10) -------------------------------------------
// #2315: SetBoardRegion's data access. Bookkeeping only -- these methods
// write only board.region_id and board_region_history and never touch
// sensor placement (sensor.region_id / sensor_region_history) or reading
// attribution; see server.go's SetBoardRegion RPC doc comment.

// RegionExists reports whether regionID names a region row --
// SetBoardRegion's unknown-region check (an unknown region_id maps to
// codes.NotFound in server.go rather than a Postgres FK violation as a
// plain wrapped error).
func (r *Repository) RegionExists(ctx context.Context, regionID int64) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM region WHERE region_id = $1)
	`, regionID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check region %d exists: %w", regionID, err)
	}
	return exists, nil
}

// GetCurrentBoardRegion returns a board's recorded region and its name.
// ok=false means the board has no recorded region -- the absence of an open
// board_region_history row, with the mirror column board.region_id NULL to
// match (migration 017); it is never expressed as a sentinel region id.
// Reads via the valid_to IS NULL predicate backed by
// idx_board_region_history_current. Used by server.go both for the no-op
// refusal check before the write and to build SetBoardRegionResponse's
// post-write region fields.
func (r *Repository) GetCurrentBoardRegion(ctx context.Context, boardID int64) (regionID *int64, regionName string, err error) {
	var name *string
	err = r.db.QueryRow(ctx, `
		SELECT brh.region_id, r.name
		FROM board_region_history brh
		LEFT JOIN region r ON r.region_id = brh.region_id
		WHERE brh.board_id = $1 AND brh.valid_to IS NULL
	`, boardID).Scan(&regionID, &name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("get current recorded region for board %d: %w", boardID, err)
	}
	if name != nil {
		regionName = *name
	}
	return regionID, regionName, nil
}

// SensorRegionRow is one of a board's sensors plus the region that sensor is
// currently placed in, for SetBoardRegionResponse's FR11 nudge snapshot.
// RegionID is nil when the sensor is unplaced; RegionName is empty in that
// case. Read-only: never written by this package's board-region path (FR10).
type SensorRegionRow struct {
	SensorID   int64
	SensorName string
	RegionID   *int64
	RegionName string
}

// ListSensorRegionsForBoard returns every sensor recorded for the board
// (FR6 precedent -- no filtering by recency or config membership) with the
// region it is currently placed in, for SetBoardRegionResponse's FR11 nudge
// snapshot. Reads via v_sensor_current (migration 012), which already
// resolves the sensor_name_history SCD2 join and the region name -- the
// same precedent ListSensorDetailsForBoard follows. Purely a read: this
// deliberately runs even when the write was a no-op refusal path and never
// implies any placement change.
func (r *Repository) ListSensorRegionsForBoard(ctx context.Context, boardID int64) ([]SensorRegionRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT
			sc.sensor_id,
			COALESCE(sc.sensor_name, ''),
			sc.region_id,
			COALESCE(sc.region_name, '')
		FROM v_sensor_current sc
		WHERE sc.board_id = $1
		ORDER BY sc.sensor_id
	`, boardID)
	if err != nil {
		return nil, fmt.Errorf("list sensor regions for board %d: %w", boardID, err)
	}
	defer rows.Close()

	var sensors []SensorRegionRow
	for rows.Next() {
		var s SensorRegionRow
		if err := rows.Scan(&s.SensorID, &s.SensorName, &s.RegionID, &s.RegionName); err != nil {
			return nil, fmt.Errorf("scan sensor region row: %w", err)
		}
		sensors = append(sensors, s)
	}
	return sensors, rows.Err()
}

// SetBoardRegion writes a board's recorded region (FR10): closes the
// currently-open board_region_history row, opens one for the new region,
// and syncs the mirror column board.region_id -- all in one transaction,
// per AGENTS.md section SCD2's close-and-open pattern.
//
// regionID == nil clears the recorded region: it closes the open history
// row (if any) and sets the mirror column to NULL, opening no new row -- a
// board's un-recorded state is the absence of an open row, per migration
// 017. This mirrors ClearBoardOwner's close-without-reopen shape.
//
// Bookkeeping only (FR10): this is the only board-region write, and it
// writes only board.region_id and board_region_history. It never touches
// sensor.region_id, sensor_region_history, or any reading -- changing a
// board's recorded region must never change sensor placement or reading
// attribution.
//
// Callers (server.go's SetBoardRegion RPC) are responsible for the
// unknown-board and unknown-region checks and the no-op refusal (setting
// the already-recorded region, or clearing a region that is not recorded)
// before calling this -- this method performs the close-and-open
// unconditionally, mirroring ReassignBoardOwner's tx shape.
func (r *Repository) SetBoardRegion(ctx context.Context, boardID int64, regionID *int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin set board region tx for board %d: %w", boardID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	if _, err := tx.Exec(ctx, `
		UPDATE board_region_history SET valid_to = NOW()
		WHERE board_id = $1 AND valid_to IS NULL
	`, boardID); err != nil {
		return fmt.Errorf("close open board_region_history row for board %d: %w", boardID, err)
	}

	// Open a new row only when recording a region; a clear closes without
	// re-opening (see doc comment above).
	if regionID != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO board_region_history (board_id, region_id) VALUES ($1, $2)
		`, boardID, *regionID); err != nil {
			return fmt.Errorf("insert board_region_history row for board %d: %w", boardID, err)
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE board SET region_id = $2 WHERE board_id = $1
	`, boardID, regionID); err != nil {
		return fmt.Errorf("sync board.region_id mirror for board %d: %w", boardID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit set board region tx for board %d: %w", boardID, err)
	}
	return nil
}

// -- #2316: GetRegionTree's data access (FR6 region tree view) ---------------

// RegionTreeRow is one region of the requested subtree (or the whole
// forest) with its DIRECT sensor count -- sensors currently placed in that
// region only, from open sensor_region_history rows. The inclusive count
// (region + descendants) is computed by the caller over the assembled
// tree, not here.
type RegionTreeRow struct {
	RegionID         int64
	ParentRegionID   *int64
	Name             string
	SensorCount      int64
	OwnerDisplayName string
	FullPath         string
}

// GetRegionTree returns every region of the current tree with each
// region's direct sensor count: the whole forest when rootRegionID is 0,
// otherwise the subtree rooted at rootRegionID (drill-down, FR6).
//
// The subtree is bounded by a recursive CTE over region.parent_region_id --
// the same current-parent walk v_region_path performs (FR4 deliberately
// left v_region_path unchanged; this is a current-state view). Sensor
// counts aggregate open sensor_region_history rows (valid_to IS NULL),
// i.e. CURRENT placement only -- a sensor's unplaced state is the absence
// of an open row, so it contributes to no region's count.
//
// Sibling ordering (alphabetical by name, FR6) is deliberately NOT done
// here: rows are returned unordered and the server assembles the tree,
// sorts siblings, and computes inclusive counts in one pass.
func (r *Repository) GetRegionTree(ctx context.Context, rootRegionID int64) ([]RegionTreeRow, error) {
	rows, err := r.db.Query(ctx, `
		WITH RECURSIVE subtree AS (
			SELECT region_id, parent_region_id, name, owner_leaflab_user_id
			FROM region
			WHERE ($1 = 0 AND parent_region_id IS NULL) OR region_id = $1
			UNION ALL
			SELECT rg.region_id, rg.parent_region_id, rg.name, rg.owner_leaflab_user_id
			FROM region rg
			JOIN subtree st ON rg.parent_region_id = st.region_id
		),
		counts AS (
			SELECT srh.region_id, COUNT(*) AS sensor_count
			FROM sensor_region_history srh
			WHERE srh.valid_to IS NULL
			GROUP BY srh.region_id
		)
		SELECT st.region_id, st.parent_region_id, st.name,
		       COALESCE(c.sensor_count, 0)::BIGINT,
		       COALESCE(u.display_name, ''),
		       COALESCE(rp.path_name, st.name)
		FROM subtree st
		LEFT JOIN counts c ON c.region_id = st.region_id
		LEFT JOIN leaflab_user u ON u.leaflab_user_id = st.owner_leaflab_user_id
		LEFT JOIN v_region_path rp ON rp.region_id = st.region_id
	`, rootRegionID)
	if err != nil {
		return nil, fmt.Errorf("query region tree (root %d): %w", rootRegionID, err)
	}
	defer rows.Close()

	var regions []RegionTreeRow
	for rows.Next() {
		var row RegionTreeRow
		if err := rows.Scan(
			&row.RegionID,
			&row.ParentRegionID,
			&row.Name,
			&row.SensorCount,
			&row.OwnerDisplayName,
			&row.FullPath,
		); err != nil {
			return nil, fmt.Errorf("scan region tree row: %w", err)
		}
		regions = append(regions, row)
	}
	return regions, rows.Err()
}

// DevOfferInput is a dev firmware offer to queue for one board.
type DevOfferInput struct {
	Build     int64
	SHA256    string
	Size      int64
	Location  string
	GitCommit string // empty when the uploader did not report one
}

// ownedWithinWindow keeps a row of table only when its tsColumn falls in the
// current ownership's history window (see visibility.go). A full-history owner
// sees every row. Callers must run it over a query whose FROM is table.
func ownedWithinWindow(table, tsColumn string) string {
	return fmt.Sprintf(`EXISTS (SELECT 1 FROM board_owner_history boh
		WHERE boh.board_id = %[1]s.board_id AND boh.valid_to IS NULL
		  AND (boh.full_history OR %[1]s.%[2]s >= boh.valid_from))`, table, tsColumn)
}

// GetDevOfferCommit returns the source commit of the board's newest dev offer
// of a build queued in the current ownership; empty when there is none or it
// recorded none.
func (r *Repository) GetDevOfferCommit(ctx context.Context, boardID, build int64) (string, error) {
	var commit string
	err := r.db.QueryRow(ctx, `SELECT COALESCE(git_commit, '') FROM firmware_offer
		WHERE board_id = $1 AND channel = 'dev' AND build_number = $2
		  AND `+ownedWithinWindow("firmware_offer", "queued_at")+`
		ORDER BY queued_at DESC, firmware_offer_id DESC LIMIT 1`, boardID, build).Scan(&commit)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get dev offer commit for board %d build %d: %w", boardID, build, err)
	}
	return commit, nil
}

// FirmwareStatusRow is a board's most recent firmware report.
type FirmwareStatusRow struct {
	ReportedAt       time.Time
	RunningBuild     *int64
	DevOTA           bool
	LastUpdateResult *string
	LastUpdateReason *string
	LoginKind        string
	LastConnectAt    *time.Time
	HardwareTarget   *string
	AntiRollbackMark *int64
	// TrustAnchorMarker is the running image's, as the board reported it.
	TrustAnchorMarker *string
}

// QueueDevOffer closes the board's current dev offer and opens the new one in
// one transaction, so a newer offer always supersedes the older.
func (r *Repository) QueueDevOffer(ctx context.Context, boardID, queuedByUserID int64, in DevOfferInput) (time.Time, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("begin queue offer tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	now := time.Now()
	if _, err := tx.Exec(ctx, `UPDATE firmware_offer SET superseded_at = $2
		WHERE board_id = $1 AND channel = 'dev' AND superseded_at IS NULL`, boardID, now); err != nil {
		return time.Time{}, fmt.Errorf("supersede offer for board %d: %w", boardID, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO firmware_offer
		(board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id, queued_at, git_commit)
		VALUES ($1, 'dev', $2, $3, $4, $5, $6, $7, NULLIF($8, ''))`,
		boardID, in.Build, in.SHA256, in.Size, in.Location, queuedByUserID, now, in.GitCommit); err != nil {
		return time.Time{}, fmt.Errorf("insert offer for board %d: %w", boardID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return time.Time{}, fmt.Errorf("commit queue offer: %w", err)
	}
	return now, nil
}

// GetLatestFirmwareReport returns the board's newest firmware report;
// found=false when it has never reported.
func (r *Repository) GetLatestFirmwareReport(ctx context.Context, boardID int64) (FirmwareStatusRow, bool, error) {
	var row FirmwareStatusRow
	err := r.db.QueryRow(ctx, `SELECT reported_at, running_build, dev_ota, last_update_result,
			last_update_reason, login_kind, last_connect_at, hardware_target, anti_rollback_mark,
			trust_anchor_marker
		FROM board_firmware_report WHERE board_id = $1
		ORDER BY reported_at DESC, board_firmware_report_id DESC LIMIT 1`, boardID).Scan(
		&row.ReportedAt, &row.RunningBuild, &row.DevOTA, &row.LastUpdateResult,
		&row.LastUpdateReason, &row.LoginKind, &row.LastConnectAt, &row.HardwareTarget, &row.AntiRollbackMark,
		&row.TrustAnchorMarker)
	if errors.Is(err, pgx.ErrNoRows) {
		return FirmwareStatusRow{}, false, nil
	}
	if err != nil {
		return FirmwareStatusRow{}, false, fmt.Errorf("get firmware report for board %d: %w", boardID, err)
	}
	return row, true, nil
}

// ListLatestFirmwareReports returns each board's newest firmware report in one
// query. Boards that never reported are absent.
func (r *Repository) ListLatestFirmwareReports(ctx context.Context, boardIDs []int64) (map[int64]FirmwareStatusRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT ids.board_id, latest.*
		FROM unnest($1::bigint[]) AS ids(board_id)
		CROSS JOIN LATERAL (
			SELECT reported_at, running_build, dev_ota, last_update_result, last_update_reason,
				login_kind, last_connect_at, hardware_target, anti_rollback_mark, trust_anchor_marker
			FROM board_firmware_report
			WHERE board_id = ids.board_id
			ORDER BY reported_at DESC, board_firmware_report_id DESC LIMIT 1
		) latest`, boardIDs)
	if err != nil {
		return nil, fmt.Errorf("list latest firmware reports: %w", err)
	}
	defer rows.Close()
	out := map[int64]FirmwareStatusRow{}
	for rows.Next() {
		var boardID int64
		var row FirmwareStatusRow
		if err := rows.Scan(&boardID, &row.ReportedAt, &row.RunningBuild, &row.DevOTA, &row.LastUpdateResult,
			&row.LastUpdateReason, &row.LoginKind, &row.LastConnectAt, &row.HardwareTarget, &row.AntiRollbackMark,
			&row.TrustAnchorMarker); err != nil {
			return nil, fmt.Errorf("scan firmware report: %w", err)
		}
		out[boardID] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list latest firmware reports: %w", err)
	}
	return out, nil
}

var (
	// ErrFirmwareReleaseNotNewer means the build number does not exceed every
	// recorded release's, withdrawn ones included.
	ErrFirmwareReleaseNotNewer = errors.New("firmware release build number is not newer")
	// ErrFirmwareReleaseNotFound means no release has the given id.
	ErrFirmwareReleaseNotFound = errors.New("firmware release not found")
	// ErrFirmwareReleaseWithdrawn means a withdrawn release was approved.
	ErrFirmwareReleaseWithdrawn = errors.New("firmware release is withdrawn")
)

// FirmwareFlashPartRow is one part of a release's USB flash set.
type FirmwareFlashPartRow struct {
	Name      string
	Offset    int64
	Size      int64
	SHA256    string
	ObjectKey string // LeafLab's own storage key, never a URL
}

// FirmwareReleaseInput is a verified production release to record. Chip,
// FlashSize and FlashParts are empty for an OTA-only release.
type FirmwareReleaseInput struct {
	BuildNumber        int64
	HardwareTarget     string
	TrustAnchorMarker  string
	SigningKeySlot     int32
	ImageSHA256        string // whole signed file
	PayloadSizeBytes   int64
	PayloadSHA256      string
	GitCommit          string
	ObjectKey          string // LeafLab's own storage key, never a URL
	RegistryArtifactID string
	Chip               string
	FlashSize          string
	FlashParts         []FirmwareFlashPartRow
}

// FirmwareReleaseRow is a recorded release. WithdrawnAt is nil while published.
type FirmwareReleaseRow struct {
	ReleaseID int64
	FirmwareReleaseInput
	PublishedAt    time.Time
	WithdrawnAt    *time.Time
	WithdrawnBy    *string
	WithdrawReason *string
}

// FirmwareApprovalRow is one board's approval of a release.
type FirmwareApprovalRow struct {
	ApprovalID     int64
	BoardID        int64
	ReleaseID      int64
	ApprovedBy     int64
	ApprovedAt     time.Time
	State          string // pending, installed, cancelled or superseded
	StateChangedAt time.Time
}

const firmwareReleaseColumns = `firmware_release_id, build_number, hardware_target,
	trust_anchor_marker, signing_key_slot, image_sha256, payload_size_bytes, payload_sha256,
	git_commit, object_key, registry_artifact_id, published_at,
	withdrawn_at, withdrawn_by, withdraw_reason, chip, flash_size`

const firmwareApprovalColumns = `firmware_release_approval_id, board_id, firmware_release_id,
	approved_by_leaflab_user_id, approved_at, state, state_changed_at`

func scanFirmwareRelease(row pgx.Row) (FirmwareReleaseRow, error) {
	var out FirmwareReleaseRow
	err := row.Scan(&out.ReleaseID, &out.BuildNumber, &out.HardwareTarget,
		&out.TrustAnchorMarker, &out.SigningKeySlot, &out.ImageSHA256, &out.PayloadSizeBytes, &out.PayloadSHA256,
		&out.GitCommit, &out.ObjectKey, &out.RegistryArtifactID, &out.PublishedAt,
		&out.WithdrawnAt, &out.WithdrawnBy, &out.WithdrawReason, &out.Chip, &out.FlashSize)
	return out, err
}

func scanFirmwareApproval(row pgx.Row) (FirmwareApprovalRow, error) {
	var out FirmwareApprovalRow
	err := row.Scan(&out.ApprovalID, &out.BoardID, &out.ReleaseID,
		&out.ApprovedBy, &out.ApprovedAt, &out.State, &out.StateChangedAt)
	return out, err
}

// InsertFirmwareRelease records a release, or returns ErrFirmwareReleaseNotNewer.
func (r *Repository) InsertFirmwareRelease(ctx context.Context, in FirmwareReleaseInput) (FirmwareReleaseRow, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return FirmwareReleaseRow{}, fmt.Errorf("begin firmware release tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	// Serializes writers (readers are unaffected) so the max below cannot go stale.
	if _, err := tx.Exec(ctx, `LOCK TABLE firmware_release IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return FirmwareReleaseRow{}, fmt.Errorf("lock firmware_release: %w", err)
	}
	var newest int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(build_number), 0) FROM firmware_release`).Scan(&newest); err != nil {
		return FirmwareReleaseRow{}, fmt.Errorf("read max firmware build: %w", err)
	}
	if in.BuildNumber <= newest {
		return FirmwareReleaseRow{}, ErrFirmwareReleaseNotNewer
	}
	out, err := scanFirmwareRelease(tx.QueryRow(ctx, `
		INSERT INTO firmware_release (build_number, hardware_target, trust_anchor_marker,
			signing_key_slot, image_sha256, payload_size_bytes, payload_sha256, git_commit,
			object_key, registry_artifact_id, chip, flash_size)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING `+firmwareReleaseColumns,
		in.BuildNumber, in.HardwareTarget, in.TrustAnchorMarker,
		in.SigningKeySlot, in.ImageSHA256, in.PayloadSizeBytes, in.PayloadSHA256, in.GitCommit,
		in.ObjectKey, in.RegistryArtifactID, in.Chip, in.FlashSize))
	if err != nil {
		return FirmwareReleaseRow{}, fmt.Errorf("insert firmware release build %d: %w", in.BuildNumber, err)
	}
	for _, part := range in.FlashParts {
		if _, err := tx.Exec(ctx, `
			INSERT INTO firmware_release_flash_part (firmware_release_id, name, part_offset, size, sha256, object_key)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			out.ReleaseID, part.Name, part.Offset, part.Size, part.SHA256, part.ObjectKey); err != nil {
			return FirmwareReleaseRow{}, fmt.Errorf("insert firmware flash part %q for build %d: %w", part.Name, in.BuildNumber, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return FirmwareReleaseRow{}, fmt.Errorf("commit firmware release build %d: %w", in.BuildNumber, err)
	}
	out.FlashParts = in.FlashParts
	return out, nil
}

// GetFirmwareFlashSet returns a release's USB flash-set parts ordered by
// offset, or no parts when the release is OTA-only.
func (r *Repository) GetFirmwareFlashSet(ctx context.Context, releaseID int64) ([]FirmwareFlashPartRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT name, part_offset, size, sha256, object_key
		FROM firmware_release_flash_part
		WHERE firmware_release_id = $1
		ORDER BY part_offset, name`, releaseID)
	if err != nil {
		return nil, fmt.Errorf("list firmware flash set %d: %w", releaseID, err)
	}
	defer rows.Close()
	var out []FirmwareFlashPartRow
	for rows.Next() {
		var part FirmwareFlashPartRow
		if err := rows.Scan(&part.Name, &part.Offset, &part.Size, &part.SHA256, &part.ObjectKey); err != nil {
			return nil, fmt.Errorf("scan firmware flash part %d: %w", releaseID, err)
		}
		out = append(out, part)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list firmware flash set %d: %w", releaseID, err)
	}
	return out, nil
}

// GetFirmwareReleaseByBuild returns the release imported for a build number,
// withdrawn or not; found is false when the build was never imported.
func (r *Repository) GetFirmwareReleaseByBuild(ctx context.Context, buildNumber int64) (FirmwareReleaseRow, bool, error) {
	out, err := scanFirmwareRelease(r.db.QueryRow(ctx, `SELECT `+firmwareReleaseColumns+`
		FROM firmware_release WHERE build_number = $1`, buildNumber))
	if errors.Is(err, pgx.ErrNoRows) {
		return FirmwareReleaseRow{}, false, nil
	}
	if err != nil {
		return FirmwareReleaseRow{}, false, fmt.Errorf("get firmware release build %d: %w", buildNumber, err)
	}
	return out, true, nil
}

// GetFirmwareRelease returns a release by id, withdrawn or not.
func (r *Repository) GetFirmwareRelease(ctx context.Context, releaseID int64) (FirmwareReleaseRow, bool, error) {
	out, err := scanFirmwareRelease(r.db.QueryRow(ctx, `SELECT `+firmwareReleaseColumns+`
		FROM firmware_release WHERE firmware_release_id = $1`, releaseID))
	if errors.Is(err, pgx.ErrNoRows) {
		return FirmwareReleaseRow{}, false, nil
	}
	if err != nil {
		return FirmwareReleaseRow{}, false, fmt.Errorf("get firmware release %d: %w", releaseID, err)
	}
	return out, true, nil
}

// MaxFirmwareBuildNumber returns the highest build ever recorded, withdrawn
// releases included, or 0 when there is none.
func (r *Repository) MaxFirmwareBuildNumber(ctx context.Context) (int64, error) {
	var newest int64
	if err := r.db.QueryRow(ctx, `SELECT COALESCE(MAX(build_number), 0) FROM firmware_release`).Scan(&newest); err != nil {
		return 0, fmt.Errorf("read max firmware build: %w", err)
	}
	return newest, nil
}

// ReplaceFirmwarePromotions stores the environment's promotion history.
func (r *Repository) ReplaceFirmwarePromotions(ctx context.Context, promotions []firmwarePromotion) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin promotion tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	// Serializes writers (readers are unaffected), so two replicas cannot collide.
	if _, err := tx.Exec(ctx, `LOCK TABLE firmware_promotion IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("lock firmware_promotion: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM firmware_promotion`); err != nil {
		return fmt.Errorf("clear firmware_promotion: %w", err)
	}
	for _, p := range promotions {
		if _, err := tx.Exec(ctx, `INSERT INTO firmware_promotion
			(registry_promotion_id, registry_artifact_id, build_number, valid_from, valid_to)
			VALUES ($1, $2, $3, $4, $5)`,
			p.PromotionID, p.ArtifactID, p.BuildNumber, p.ValidFrom, p.ValidTo); err != nil {
			return fmt.Errorf("insert promotion %s: %w", p.PromotionID, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit firmware promotions: %w", err)
	}
	return nil
}

// IsFirmwareReleasePromoted reports whether boards without dev updates may
// have the release.
func (r *Repository) IsFirmwareReleasePromoted(ctx context.Context, releaseID int64) (bool, error) {
	var ok bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM firmware_promoted_release
		WHERE firmware_release_id = $1)`, releaseID).Scan(&ok); err != nil {
		return false, fmt.Errorf("check promotion of release %d: %w", releaseID, err)
	}
	return ok, nil
}

// ListPublishedFirmwareReleases returns a hardware target's non-withdrawn
// releases, newest build first; promotedOnly keeps those promoted here.
func (r *Repository) ListPublishedFirmwareReleases(ctx context.Context, hardwareTarget string, promotedOnly bool) ([]FirmwareReleaseRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+firmwareReleaseColumns+`
		FROM firmware_release
		WHERE hardware_target = $1 AND withdrawn_at IS NULL
			AND (NOT $2 OR firmware_release_id IN (SELECT firmware_release_id FROM firmware_promoted_release))
		ORDER BY build_number DESC`, hardwareTarget, promotedOnly)
	if err != nil {
		return nil, fmt.Errorf("list firmware releases for %q: %w", hardwareTarget, err)
	}
	defer rows.Close()
	var out []FirmwareReleaseRow
	for rows.Next() {
		row, err := scanFirmwareRelease(rows)
		if err != nil {
			return nil, fmt.Errorf("scan firmware release: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list firmware releases for %q: %w", hardwareTarget, err)
	}
	return out, nil
}

// BoardReleaseRow is a release plus the board's most recent approval of it,
// both approval fields nil when it was never approved.
type BoardReleaseRow struct {
	FirmwareReleaseRow
	Promoted        bool
	ApprovalState   *string
	ApprovalChanged *time.Time
}

// ListBoardFirmwareHistory returns every release for a hardware target,
// withdrawn ones included, newest build first.
func (r *Repository) ListBoardFirmwareHistory(ctx context.Context, boardID int64, hardwareTarget string) ([]BoardReleaseRow, error) {
	rows, err := r.db.Query(ctx, `
		WITH latest AS (
			SELECT DISTINCT ON (firmware_release_id) firmware_release_id, state, state_changed_at
			FROM firmware_release_approval
			-- An earlier owner's approvals are not the current owner's history.
			WHERE board_id = $1 AND `+ownedWithinWindow("firmware_release_approval", "approved_at")+`
			ORDER BY firmware_release_id, firmware_release_approval_id DESC
		)
		SELECT `+firmwareReleaseColumns+`,
			firmware_release_id IN (SELECT firmware_release_id FROM firmware_promoted_release),
			latest.state, latest.state_changed_at
		FROM firmware_release
		LEFT JOIN latest USING (firmware_release_id)
		WHERE hardware_target = $2
		ORDER BY build_number DESC`, boardID, hardwareTarget)
	if err != nil {
		return nil, fmt.Errorf("list firmware history for board %d: %w", boardID, err)
	}
	defer rows.Close()
	var out []BoardReleaseRow
	for rows.Next() {
		var row BoardReleaseRow
		if err := rows.Scan(&row.ReleaseID, &row.BuildNumber, &row.HardwareTarget,
			&row.TrustAnchorMarker, &row.SigningKeySlot, &row.ImageSHA256, &row.PayloadSizeBytes, &row.PayloadSHA256,
			&row.GitCommit, &row.ObjectKey, &row.RegistryArtifactID, &row.PublishedAt,
			&row.WithdrawnAt, &row.WithdrawnBy, &row.WithdrawReason, &row.Chip, &row.FlashSize,
			&row.Promoted, &row.ApprovalState, &row.ApprovalChanged); err != nil {
			return nil, fmt.Errorf("scan firmware history: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list firmware history for board %d: %w", boardID, err)
	}
	return out, nil
}

// WithdrawFirmwareRelease withdraws a release and cancels its pending approvals
// in one transaction. Withdrawing again keeps the first withdrawal.
func (r *Repository) WithdrawFirmwareRelease(ctx context.Context, releaseID int64, withdrawnBy, reason string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin withdraw tx for release %d: %w", releaseID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	// Takes the row lock that InsertFirmwareApproval's FOR SHARE waits on.
	tag, err := tx.Exec(ctx, `
		UPDATE firmware_release
		SET withdrawn_at = NOW(), withdrawn_by = $2, withdraw_reason = $3
		WHERE firmware_release_id = $1 AND withdrawn_at IS NULL`, releaseID, withdrawnBy, reason)
	if err != nil {
		return fmt.Errorf("withdraw firmware release %d: %w", releaseID, err)
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM firmware_release WHERE firmware_release_id = $1)`, releaseID).Scan(&exists); err != nil {
			return fmt.Errorf("look up firmware release %d: %w", releaseID, err)
		}
		if !exists {
			return ErrFirmwareReleaseNotFound
		}
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE firmware_release_approval SET state = 'cancelled', state_changed_at = NOW()
		WHERE firmware_release_id = $1 AND state = 'pending'`, releaseID); err != nil {
		return fmt.Errorf("cancel approvals of release %d: %w", releaseID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit withdraw of release %d: %w", releaseID, err)
	}
	return nil
}

// InsertFirmwareApproval opens a pending approval, superseding the board's
// older pending one and its open dev offer. A withdrawn release is refused.
func (r *Repository) InsertFirmwareApproval(ctx context.Context, boardID, releaseID, approvedByUserID int64) (FirmwareApprovalRow, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return FirmwareApprovalRow{}, fmt.Errorf("begin approval tx for board %d: %w", boardID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	// Serializes approvals of one board, so both cannot open a pending row.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM board WHERE board_id = $1 FOR NO KEY UPDATE`, boardID); err != nil {
		return FirmwareApprovalRow{}, fmt.Errorf("lock board %d: %w", boardID, err)
	}
	// The board may have changed hands since the caller was authorized.
	var handedOver bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM board_owner_history WHERE board_id = $1)
		   AND NOT EXISTS(SELECT 1 FROM board_owner_history
		                  WHERE board_id = $1 AND leaflab_user_id = $2 AND valid_to IS NULL)`,
		boardID, approvedByUserID).Scan(&handedOver); err != nil {
		return FirmwareApprovalRow{}, fmt.Errorf("check owner of board %d: %w", boardID, err)
	}
	if handedOver {
		return FirmwareApprovalRow{}, ErrNotBoardOwner
	}
	// Holds off a concurrent withdrawal until this approval is visible to it.
	var withdrawnAt *time.Time
	err = tx.QueryRow(ctx, `SELECT withdrawn_at FROM firmware_release WHERE firmware_release_id = $1 FOR SHARE`, releaseID).Scan(&withdrawnAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return FirmwareApprovalRow{}, ErrFirmwareReleaseNotFound
	}
	if err != nil {
		return FirmwareApprovalRow{}, fmt.Errorf("lock firmware release %d: %w", releaseID, err)
	}
	if withdrawnAt != nil {
		return FirmwareApprovalRow{}, ErrFirmwareReleaseWithdrawn
	}
	if _, err := tx.Exec(ctx, `
		UPDATE firmware_release_approval SET state = 'superseded', state_changed_at = NOW()
		WHERE board_id = $1 AND state = 'pending'`, boardID); err != nil {
		return FirmwareApprovalRow{}, fmt.Errorf("supersede approval for board %d: %w", boardID, err)
	}
	// Dev offers never close by themselves; an older one would replace the approved build.
	if _, err := tx.Exec(ctx, `
		UPDATE firmware_offer SET superseded_at = NOW()
		WHERE board_id = $1 AND channel = 'dev' AND superseded_at IS NULL`, boardID); err != nil {
		return FirmwareApprovalRow{}, fmt.Errorf("supersede dev offer for board %d: %w", boardID, err)
	}
	out, err := scanFirmwareApproval(tx.QueryRow(ctx, `
		INSERT INTO firmware_release_approval (board_id, firmware_release_id, approved_by_leaflab_user_id)
		VALUES ($1, $2, $3)
		RETURNING `+firmwareApprovalColumns, boardID, releaseID, approvedByUserID))
	if err != nil {
		return FirmwareApprovalRow{}, fmt.Errorf("insert approval for board %d: %w", boardID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return FirmwareApprovalRow{}, fmt.Errorf("commit approval for board %d: %w", boardID, err)
	}
	return out, nil
}

// CancelFirmwareApproval cancels the board's pending approval; false when
// there is none.
func (r *Repository) CancelFirmwareApproval(ctx context.Context, boardID int64) (bool, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE firmware_release_approval SET state = 'cancelled', state_changed_at = NOW()
		WHERE board_id = $1 AND state = 'pending'`, boardID)
	if err != nil {
		return false, fmt.Errorf("cancel approval for board %d: %w", boardID, err)
	}
	return tag.RowsAffected() > 0, nil
}

// ListFirmwareApprovalsInEffect returns the boards' pending and installed
// approvals approved in their current ownership, in one query.
func (r *Repository) ListFirmwareApprovalsInEffect(ctx context.Context, boardIDs []int64) ([]FirmwareApprovalRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+firmwareApprovalColumns+`
		FROM firmware_release_approval
		WHERE board_id = ANY($1) AND state IN ('pending', 'installed')
		  AND `+ownedWithinWindow("firmware_release_approval", "approved_at"), boardIDs)
	if err != nil {
		return nil, fmt.Errorf("list firmware approvals: %w", err)
	}
	defer rows.Close()
	var out []FirmwareApprovalRow
	for rows.Next() {
		row, err := scanFirmwareApproval(rows)
		if err != nil {
			return nil, fmt.Errorf("scan firmware approval: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list firmware approvals: %w", err)
	}
	return out, nil
}

// GetPendingFirmwareApproval returns the board's pending approval made in its
// current ownership; found=false when there is none.
func (r *Repository) GetPendingFirmwareApproval(ctx context.Context, boardID int64) (FirmwareApprovalRow, bool, error) {
	out, err := scanFirmwareApproval(r.db.QueryRow(ctx, `
		SELECT `+firmwareApprovalColumns+`
		FROM firmware_release_approval
		WHERE board_id = $1 AND state = 'pending'
		  AND `+ownedWithinWindow("firmware_release_approval", "approved_at"), boardID))
	if errors.Is(err, pgx.ErrNoRows) {
		return FirmwareApprovalRow{}, false, nil
	}
	if err != nil {
		return FirmwareApprovalRow{}, false, fmt.Errorf("get pending approval for board %d: %w", boardID, err)
	}
	return out, true, nil
}

// -- Browser flash ------------------------------------------------------------

// Browser flash refusals, distinguished so the UI can say whether no release
// has a complete flash set or just none matches this chip.
var (
	ErrBrowserFlashNoCompleteRelease = errors.New("no promoted unwithdrawn release has a complete flash set")
	ErrBrowserFlashIncompatibleChip  = errors.New("no complete release matches the chip type and flash size")
)

// browserFlashCompleteSetCount is every part a complete USB flash set carries.
const browserFlashCompleteSetCount = 4

// browserFlashEligibleReleasePredicate matches promoted, unwithdrawn releases
// whose flash set holds every part and names a chip and flash size.
var browserFlashEligibleReleasePredicate = fmt.Sprintf(`
	r.withdrawn_at IS NULL
	AND r.chip <> ''
	AND r.flash_size <> ''
	AND (SELECT count(*) FROM firmware_release_flash_part fp
		WHERE fp.firmware_release_id = r.firmware_release_id) = %d`, browserFlashCompleteSetCount)

// NewestBrowserFlashRelease returns the newest promoted, unwithdrawn release
// with a complete flash set matching chipType and flashSize. When none matches
// it returns ErrBrowserFlashIncompatibleChip if any complete release exists,
// otherwise ErrBrowserFlashNoCompleteRelease.
func (r *Repository) NewestBrowserFlashRelease(ctx context.Context, chipType, flashSize string) (FirmwareReleaseRow, []FirmwareFlashPartRow, bool, error) {
	row, err := scanFirmwareRelease(r.db.QueryRow(ctx, `
		SELECT `+firmwareReleaseColumns+`
		FROM firmware_release r
		WHERE r.firmware_release_id IN (SELECT firmware_release_id FROM firmware_promoted_release)
		  AND `+browserFlashEligibleReleasePredicate+`
		  AND r.chip = $1 AND r.flash_size = $2
		ORDER BY r.build_number DESC
		LIMIT 1`, chipType, flashSize))
	if errors.Is(err, pgx.ErrNoRows) {
		var anyComplete bool
		if err := r.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM firmware_release r
				JOIN firmware_promoted_release p ON p.firmware_release_id = r.firmware_release_id
				WHERE `+browserFlashEligibleReleasePredicate+`
			)`).Scan(&anyComplete); err != nil {
			return FirmwareReleaseRow{}, nil, false, fmt.Errorf("check complete browser flash release: %w", err)
		}
		if anyComplete {
			return FirmwareReleaseRow{}, nil, false, ErrBrowserFlashIncompatibleChip
		}
		return FirmwareReleaseRow{}, nil, false, ErrBrowserFlashNoCompleteRelease
	}
	if err != nil {
		return FirmwareReleaseRow{}, nil, false, fmt.Errorf("get newest browser flash release: %w", err)
	}
	parts, err := r.GetFirmwareFlashSet(ctx, row.ReleaseID)
	if err != nil {
		return FirmwareReleaseRow{}, nil, false, err
	}
	return row, parts, true, nil
}

// BrowserFlashReleasePart returns one part of an eligible release's flash set;
// found=false when the release is ineligible or the part does not exist.
func (r *Repository) BrowserFlashReleasePart(ctx context.Context, releaseID int64, partName string) (FirmwareFlashPartRow, bool, error) {
	var part FirmwareFlashPartRow
	err := r.db.QueryRow(ctx, `
		SELECT fp.name, fp.part_offset, fp.size, fp.sha256, fp.object_key
		FROM firmware_release_flash_part fp
		JOIN firmware_release r ON r.firmware_release_id = fp.firmware_release_id
		JOIN firmware_promoted_release p ON p.firmware_release_id = r.firmware_release_id
		WHERE fp.firmware_release_id = $1 AND fp.name = $2
		  AND `+browserFlashEligibleReleasePredicate+` `, releaseID, partName).Scan(
		&part.Name, &part.Offset, &part.Size, &part.SHA256, &part.ObjectKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return FirmwareFlashPartRow{}, false, nil
	}
	if err != nil {
		return FirmwareFlashPartRow{}, false, fmt.Errorf("get browser flash part %q of release %d: %w", partName, releaseID, err)
	}
	return part, true, nil
}

// BrowserFlashBoard returns the board for deviceID with its open owner and
// whether it holds an open device credential.
func (r *Repository) BrowserFlashBoard(ctx context.Context, deviceID string) (BrowserFlashBoardRow, bool, error) {
	var (
		row     BrowserFlashBoardRow
		ownerID *int64
	)
	err := r.db.QueryRow(ctx, `
		SELECT b.board_id, COALESCE(NULLIF(b.name, ''), b.device_id),
			boh.leaflab_user_id,
			EXISTS (SELECT 1 FROM device_credential dc
				WHERE dc.board_id = b.board_id AND dc.valid_to IS NULL)
		FROM board b
		LEFT JOIN board_owner_history boh ON boh.board_id = b.board_id AND boh.valid_to IS NULL
		WHERE b.device_id = $1`, deviceID).Scan(&row.BoardID, &row.DisplayName, &ownerID, &row.HasCurrentOwnerAndValidCredential)
	if errors.Is(err, pgx.ErrNoRows) {
		return BrowserFlashBoardRow{}, false, nil
	}
	if err != nil {
		return BrowserFlashBoardRow{}, false, fmt.Errorf("get browser flash board %s: %w", deviceID, err)
	}
	row.OwnerUserID = ownerID
	return row, true, nil
}

// BrowserFlashCheckIn returns a board's newest firmware report after since
// that names a running build, found=false when it has not reported.
func (r *Repository) BrowserFlashCheckIn(ctx context.Context, deviceID string, since time.Time) (BrowserFlashCheckInRow, bool, error) {
	var row BrowserFlashCheckInRow
	err := r.db.QueryRow(ctx, `
		SELECT report.running_build, report.reported_at
		FROM board_firmware_report report
		JOIN board b ON b.board_id = report.board_id
		WHERE b.device_id = $1
		  AND report.reported_at > $2
		  AND report.running_build IS NOT NULL
		ORDER BY report.reported_at DESC
		LIMIT 1`, deviceID, since).Scan(&row.BuildNumber, &row.ReportedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return BrowserFlashCheckInRow{}, false, nil
	}
	if err != nil {
		return BrowserFlashCheckInRow{}, false, fmt.Errorf("get browser flash check-in for %s: %w", deviceID, err)
	}
	return row, true, nil
}

// FindSupportUsers matches users by exact, case-insensitive name, email or a
// board they currently own (board name or device id), returning user
// identity only.
func (r *Repository) FindSupportUsers(ctx context.Context, query string) ([]SupportUser, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT u.leaflab_user_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), ''),
		       COALESCE(u.email, '')
		FROM leaflab_user u
		WHERE lower(COALESCE(u.display_name, '')) = lower($1)
		   OR lower(COALESCE(u.preferred_username, '')) = lower($1)
		   OR lower(COALESCE(u.email, '')) = lower($1)
		   OR EXISTS (
		       SELECT 1
		       FROM board_owner_history boh
		       JOIN board b ON b.board_id = boh.board_id
		       WHERE boh.leaflab_user_id = u.leaflab_user_id
		         AND boh.valid_to IS NULL
		         AND (lower(COALESCE(b.name, '')) = lower($1)
		              OR lower(b.device_id) = lower($1))
		   )
		ORDER BY u.leaflab_user_id
	`, query)
	if err != nil {
		return nil, fmt.Errorf("find support users: %w", err)
	}
	defer rows.Close()

	var users []SupportUser
	for rows.Next() {
		var u SupportUser
		if err := rows.Scan(&u.UserID, &u.DisplayName, &u.Email); err != nil {
			return nil, fmt.Errorf("scan support user: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate support users: %w", err)
	}
	return users, nil
}

// -- M17-06: board change log -----------------------------------------------

// boardChangeSelect reads one board_change_log row with the actor's display
// name (never their email) and the sensor's current name. A change is not
// about a sensor when sensor_id is NULL, and its sensor may have been renamed
// since, so the name is read from the current name history.
const boardChangeSelect = `
	SELECT l.board_change_log_id, l.board_id, l.changed_at, l.actor_user_id,
	       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), ''),
	       l.actor_credential_id, l.change_kind, l.sensor_id,
	       COALESCE(snh.name, ''), l.summary,
	       l.previous_value, l.new_value
	FROM board_change_log l
	JOIN leaflab_user u ON u.leaflab_user_id = l.actor_user_id
	LEFT JOIN sensor_name_history snh
	       ON snh.sensor_id = l.sensor_id AND snh.valid_to IS NULL
`

type boardChangeScanner interface {
	Scan(dest ...any) error
}

// scanBoardChange reads one row of boardChangeSelect.
func scanBoardChange(scanner boardChangeScanner) (boardChangeRecord, error) {
	var rec boardChangeRecord
	var previous, next []byte
	err := scanner.Scan(&rec.BoardChangeLogID, &rec.BoardID, &rec.ChangedAt, &rec.ActorUserID,
		&rec.ActorDisplayName, &rec.CredentialID, &rec.ChangeKind, &rec.SensorID,
		&rec.SensorName, &rec.Summary, &previous, &next)
	if err != nil {
		return rec, err
	}
	if len(previous) > 0 {
		rec.PreviousValue = json.RawMessage(previous)
	}
	if len(next) > 0 {
		rec.NewValue = json.RawMessage(next)
	}
	return rec, nil
}

// InsertBoardChange appends one row to board_change_log. Rows are never
// updated or deleted; the table's trigger refuses both.
func (r *Repository) InsertBoardChange(ctx context.Context, rec boardChangeRecord) (int64, error) {
	var changedAt *time.Time
	if !rec.ChangedAt.IsZero() {
		at := rec.ChangedAt
		changedAt = &at
	}
	var id int64
	if err := r.db.QueryRow(ctx, `
		INSERT INTO board_change_log (board_id, changed_at, actor_user_id, actor_credential_id,
		                              change_kind, sensor_id, summary, previous_value, new_value)
		VALUES ($1, COALESCE($2, NOW()), $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb)
		RETURNING board_change_log_id
	`, rec.BoardID, changedAt, rec.ActorUserID, rec.CredentialID, rec.ChangeKind,
		rec.SensorID, rec.Summary, nullableBoardChangeJSON(rec.PreviousValue),
		nullableBoardChangeJSON(rec.NewValue)).Scan(&id); err != nil {
		return 0, fmt.Errorf("insert board change on board %d: %w", rec.BoardID, err)
	}
	return id, nil
}

// ListBoardChanges returns a board's changes newest first, at most limit rows
// (limit <= 0 means boardChangeDefaultLimit).
func (r *Repository) ListBoardChanges(ctx context.Context, boardID int64, limit int) ([]boardChangeRecord, error) {
	if limit <= 0 {
		limit = boardChangeDefaultLimit
	}
	rows, err := r.db.Query(ctx, boardChangeSelect+`
		WHERE l.board_id = $1
		ORDER BY l.changed_at DESC, l.board_change_log_id DESC
		LIMIT $2
	`, boardID, limit)
	if err != nil {
		return nil, fmt.Errorf("list board changes for board %d: %w", boardID, err)
	}
	defer rows.Close()

	var out []boardChangeRecord
	for rows.Next() {
		rec, err := scanBoardChange(rows)
		if err != nil {
			return nil, fmt.Errorf("scan board change for board %d: %w", boardID, err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate board changes for board %d: %w", boardID, err)
	}
	return out, nil
}

// GetLatestBoardChange returns a board's newest change; found is false when
// the board has none.
func (r *Repository) GetLatestBoardChange(ctx context.Context, boardID int64) (boardChangeRecord, bool, error) {
	rec, err := scanBoardChange(r.db.QueryRow(ctx, boardChangeSelect+`
		WHERE l.board_id = $1
		ORDER BY l.changed_at DESC, l.board_change_log_id DESC
		LIMIT 1
	`, boardID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return boardChangeRecord{}, false, nil
		}
		return boardChangeRecord{}, false, fmt.Errorf("get latest board change for board %d: %w", boardID, err)
	}
	return rec, true, nil
}
