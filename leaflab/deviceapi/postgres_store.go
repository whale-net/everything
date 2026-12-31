package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/leaflab/enrolment"
	"github.com/whale-net/everything/libs/go/logging"
)

// PostgresStore implements Store over the leaflab database.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

// hashCredential is the only stored form of a device credential.
func hashCredential(cred string) string {
	h := sha256.Sum256([]byte(cred))
	return hex.EncodeToString(h[:])
}

// Enrol validates the code, applies the ownership rule and, on success,
// writes board, owner, credential and code consumption in one transaction.
// Every refusal returns ErrRefused and changes nothing but failed_attempts.
func (p *PostgresStore) Enrol(ctx context.Context, req EnrolRequest, now time.Time) (int64, error) {
	// Wrong-code failures are counted on the pool so they persist.
	code, err := enrolment.Validate(ctx, p.pool, req.Code, now)
	if err != nil {
		if errors.Is(err, enrolment.ErrInvalidCode) {
			return p.repeatedEnrol(ctx, req)
		}
		return 0, err
	}

	boardID, err := p.enrolTx(ctx, req, code, now)
	if errors.Is(err, ErrRefused) {
		// A matching code used against a disallowed enrolment counts as a failed attempt.
		if ferr := enrolment.RecordFailure(ctx, p.pool, code.ID, now); ferr != nil {
			return 0, ferr
		}
	}
	return boardID, err
}

// repeatedEnrol answers a board that never received its enrolment reply: the
// code is used, but the board holds the credential that enrolment stored and
// the code's issuer still owns it. Nothing is written.
func (p *PostgresStore) repeatedEnrol(ctx context.Context, req EnrolRequest) (int64, error) {
	issuer, ok, err := enrolment.ConsumedBy(ctx, p.pool, req.Code)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ErrRefused
	}
	var boardID int64
	err = p.pool.QueryRow(ctx, `
		SELECT b.board_id FROM board b
		JOIN device_credential c ON c.board_id = b.board_id AND c.valid_to IS NULL
		JOIN board_owner_history o ON o.board_id = b.board_id AND o.valid_to IS NULL
		WHERE b.device_id = $1 AND c.credential_hash = $2 AND o.leaflab_user_id = $3`,
		req.DeviceID, hashCredential(req.Credential), issuer).Scan(&boardID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrRefused
	}
	if err != nil {
		return 0, fmt.Errorf("check repeated enrol: %w", err)
	}
	return boardID, nil
}

func (p *PostgresStore) enrolTx(ctx context.Context, req EnrolRequest, code *enrolment.Code, now time.Time) (int64, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin enrol tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Ensure the board row exists, then lock it to serialize concurrent enrolments.
	var boardID int64
	if _, err := tx.Exec(ctx, `INSERT INTO board (device_id) VALUES ($1) ON CONFLICT (device_id) DO NOTHING`, req.DeviceID); err != nil {
		return 0, fmt.Errorf("ensure board: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT board_id FROM board WHERE device_id = $1 FOR UPDATE`, req.DeviceID).Scan(&boardID); err != nil {
		return 0, fmt.Errorf("lock board: %w", err)
	}

	var ownerID int64
	hasOwner := true
	err = tx.QueryRow(ctx, `SELECT leaflab_user_id FROM board_owner_history WHERE board_id = $1 AND valid_to IS NULL`, boardID).Scan(&ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		hasOwner = false
	} else if err != nil {
		return 0, fmt.Errorf("read owner: %w", err)
	}

	// A re-pair code only works for its own board, issued by that board's current owner.
	if code.Kind == enrolment.KindRepair && (code.BoardID == nil || *code.BoardID != boardID || !hasOwner || ownerID != code.IssuerUserID) {
		return 0, ErrRefused
	}
	if hasOwner && ownerID != code.IssuerUserID {
		return 0, ErrRefused
	}

	if err := enrolment.Consume(ctx, tx, code.ID, now); err != nil {
		if errors.Is(err, enrolment.ErrInvalidCode) {
			return 0, ErrRefused
		}
		return 0, err
	}
	if err := enrolment.RecordBoard(ctx, tx, code.ID, boardID); err != nil {
		return 0, err
	}
	if !hasOwner {
		if _, err := tx.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from) VALUES ($1, $2, $3)`,
			boardID, code.IssuerUserID, now); err != nil {
			return 0, fmt.Errorf("open owner: %w", err)
		}
		// A new owner starts from the board's current setup, not the previous label.
		if _, err := tx.Exec(ctx, `UPDATE board SET name = NULL WHERE board_id = $1`, boardID); err != nil {
			return 0, fmt.Errorf("clear board name: %w", err)
		}
		// Firmware and pending changes under an earlier ownership never carry over.
		if _, err := tx.Exec(ctx, `WITH cancelled AS (
				UPDATE firmware_release_approval SET state = 'cancelled', state_changed_at = NOW()
				WHERE board_id = $1 AND state = 'pending')
			UPDATE firmware_offer SET superseded_at = NOW() WHERE board_id = $1 AND superseded_at IS NULL`,
			boardID); err != nil {
			return 0, fmt.Errorf("cancel queued firmware: %w", err)
		}
		if err := desiredstate.ClearPendingChanges(ctx, tx, boardID); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE device_credential SET valid_to = $2 WHERE board_id = $1 AND valid_to IS NULL`, boardID, now); err != nil {
		return 0, fmt.Errorf("close credential: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO device_credential (board_id, credential_hash, valid_from) VALUES ($1, $2, $3)`,
		boardID, hashCredential(req.Credential), now); err != nil {
		return 0, fmt.Errorf("open credential: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit enrol: %w", err)
	}
	return boardID, nil
}

// Authenticate accepts the board's current (valid_to IS NULL) credential, or
// its pending replacement, which this first use promotes to current.
func (p *PostgresStore) Authenticate(ctx context.Context, deviceID, credential string) error {
	hash := hashCredential(credential)
	err := checkCurrentCredential(ctx, p.pool, deviceID, hash)
	if !errors.Is(err, ErrRefused) {
		return err
	}
	return p.promoteReplacement(ctx, deviceID, hash)
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func checkCurrentCredential(ctx context.Context, q rowQuerier, deviceID, hash string) error {
	var one int
	err := q.QueryRow(ctx, `SELECT 1 FROM device_credential dc JOIN board b ON b.board_id = dc.board_id
		WHERE b.device_id = $1 AND dc.credential_hash = $2 AND dc.valid_to IS NULL`,
		deviceID, hash).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRefused
	}
	return err
}

// promoteReplacement closes the current credential and opens the pending one in
// one transaction; ErrRefused when hash is not the device's pending credential.
func (p *PostgresStore) promoteReplacement(ctx context.Context, deviceID, hash string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin promote tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// The board lock serializes with enrolment and concurrent promotions.
	var boardID int64
	err = tx.QueryRow(ctx, `SELECT board_id FROM board WHERE device_id = $1 FOR UPDATE`, deviceID).Scan(&boardID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRefused
	}
	if err != nil {
		return fmt.Errorf("lock board: %w", err)
	}
	tag, err := tx.Exec(ctx, `UPDATE device_credential SET valid_to = NOW()
		WHERE board_id = $1 AND pending_hash = $2 AND valid_to IS NULL`, boardID, hash)
	if err != nil {
		return fmt.Errorf("supersede credential: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// A concurrent exchange may have promoted it while we waited for the lock.
		return checkCurrentCredential(ctx, tx, deviceID, hash)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO device_credential (board_id, credential_hash, valid_from) VALUES ($1, $2, NOW())`,
		boardID, hash); err != nil {
		return fmt.Errorf("open replacement credential: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit promote: %w", err)
	}
	logging.Get("token").Info("replacement credential promoted", "board_id", boardID)
	return nil
}

// RegisterReplacement stores replacement's hash as pending on the current
// credential row, overwriting an earlier pending one.
func (p *PostgresStore) RegisterReplacement(ctx context.Context, deviceID, current, replacement string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE device_credential dc SET pending_hash = $3 FROM board b
		WHERE b.board_id = dc.board_id AND b.device_id = $1 AND dc.credential_hash = $2 AND dc.valid_to IS NULL`,
		deviceID, hashCredential(current), hashCredential(replacement))
	if err != nil {
		return fmt.Errorf("register replacement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRefused
	}
	return nil
}

// CurrentOffer returns the offer the board should act on, or nil: its open dev
// offer or its pending release approval. An approval supersedes the dev offers
// open at that time, so an open one beside it was queued later and wins, unless
// the board last reported dev updates off and would reject it.
func (p *PostgresStore) CurrentOffer(ctx context.Context, deviceID string) (*Offer, error) {
	prod, err := p.queryOffer(ctx, approvedOfferSQL, deviceID)
	if err != nil {
		return nil, fmt.Errorf("approved offer: %w", err)
	}
	dev, err := p.queryOffer(ctx, devOfferSQL, deviceID)
	if err != nil {
		return nil, fmt.Errorf("dev offer: %w", err)
	}
	if prod == nil || dev == nil {
		if prod != nil {
			return prod, nil
		}
		return dev, nil
	}
	var devOTA bool
	err = p.pool.QueryRow(ctx, `SELECT r.dev_ota FROM board_firmware_report r
		JOIN board b ON b.board_id = r.board_id WHERE b.device_id = $1
		ORDER BY r.reported_at DESC, r.board_firmware_report_id DESC LIMIT 1`, deviceID).Scan(&devOTA)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("dev update mode: %w", err)
	}
	if devOTA {
		return dev, nil
	}
	return prod, nil
}

const devOfferSQL = `SELECT o.build_number, o.image_sha256, o.size_bytes, o.download_location
	FROM firmware_offer o JOIN board b ON b.board_id = o.board_id
	WHERE b.device_id = $1 AND o.channel = 'dev' AND o.superseded_at IS NULL`

// The location is the whole signed image; size and digest describe its payload,
// which is what the board checks. An approval lapses with its approver's ownership.
// A release not promoted here is held back unless the board has dev updates on;
// its approval stays pending and is offered again once promoted.
const approvedOfferSQL = `SELECT r.build_number, r.payload_sha256, r.payload_size_bytes, r.object_key
	FROM firmware_release_approval a
	JOIN board b ON b.board_id = a.board_id
	JOIN firmware_release r ON r.firmware_release_id = a.firmware_release_id AND r.withdrawn_at IS NULL
	JOIN board_owner_history o ON o.board_id = a.board_id AND o.valid_to IS NULL
		AND o.leaflab_user_id = a.approved_by_leaflab_user_id
	WHERE b.device_id = $1 AND a.state = 'pending'
		AND (r.firmware_release_id IN (SELECT firmware_release_id FROM firmware_promoted_release)
			OR COALESCE((SELECT f.dev_ota FROM board_firmware_report f WHERE f.board_id = a.board_id
				ORDER BY f.reported_at DESC, f.board_firmware_report_id DESC LIMIT 1), FALSE))`

func (p *PostgresStore) queryOffer(ctx context.Context, sql, deviceID string) (*Offer, error) {
	var o Offer
	err := p.pool.QueryRow(ctx, sql, deviceID).Scan(&o.Build, &o.SHA256, &o.Size, &o.Location)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}
