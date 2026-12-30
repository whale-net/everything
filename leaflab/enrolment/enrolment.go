// Package enrolment issues and validates one-time enrolment and re-pair
// codes. Codes are short enough to type into the USB provision tool and are
// stored only as hashes; the helpers here never log, return or wrap a code
// value in an error.
package enrolment

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// TTL is how long a code stays valid after issue.
	TTL = 15 * time.Minute
	// MaxFailedAttempts is the failed-attempt count at which a code is
	// invalidated for good.
	MaxFailedAttempts = 5

	KindEnrol  = "enrol"
	KindRepair = "repair"

	// Unambiguous alphabet (no 0/O, 1/I/L).
	alphabet  = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	groupLen  = 5
	codeChars = 2 * groupLen
)

// ErrInvalidCode is returned for every rejection (unknown, expired, used,
// locked out) so callers cannot distinguish the reason.
var ErrInvalidCode = errors.New("invalid enrolment code")

// DB is the subset of pgx shared by *pgxpool.Pool and pgx.Tx the helpers use.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Code is a validated, still-unconsumed code row.
type Code struct {
	ID           int64
	Kind         string
	IssuerUserID int64
	BoardID      *int64
	ExpiresAt    time.Time
}

// Generate returns a random code formatted XXXXX-XXXXX.
func Generate() (string, error) {
	buf := make([]byte, codeChars)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate enrolment code: %w", err)
	}
	var b strings.Builder
	for i, v := range buf {
		if i == groupLen {
			b.WriteByte('-')
		}
		// 256 % 31 != 0 gives a negligible bias; acceptable for a
		// rate-limited, short-lived code.
		b.WriteByte(alphabet[int(v)%len(alphabet)])
	}
	return b.String(), nil
}

// Normalize uppercases and strips separators/whitespace, so what a human
// types matches what was displayed.
func Normalize(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		if r == '-' || r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// hashes returns the stored form: "<hash of first group>.<hash of whole
// code>". The first-group hash lets a wrong guess be counted against the
// live code(s) sharing that prefix without storing the code.
func hashes(normalized string) (lookup, stored string) {
	if len(normalized) < groupLen {
		return "", ""
	}
	lookup = sum("prefix:" + normalized[:groupLen])
	return lookup, lookup + "." + sum("code:"+normalized)
}

// Issue stores a new code hash and returns the plaintext code (shown once
// to the issuer) and its expiry. boardID must be set iff kind is KindRepair.
func Issue(ctx context.Context, db DB, kind string, issuerUserID int64, boardID *int64, now time.Time) (string, time.Time, error) {
	issued, err := IssueWithID(ctx, db, kind, issuerUserID, boardID, now)
	return issued.Code, issued.ExpiresAt, err
}

// Issued is a newly issued code. ID is its non-secret handle.
type Issued struct {
	ID        int64
	Code      string
	ExpiresAt time.Time
}

// IssueWithID is Issue that also returns the code's handle.
func IssueWithID(ctx context.Context, db DB, kind string, issuerUserID int64, boardID *int64, now time.Time) (Issued, error) {
	if (kind == KindRepair) != (boardID != nil) {
		return Issued{}, errors.New("repair codes need a board and enrol codes must not have one")
	}
	expires := now.Add(TTL)
	for attempt := 0; attempt < 5; attempt++ {
		code, err := Generate()
		if err != nil {
			return Issued{}, err
		}
		_, stored := hashes(Normalize(code))
		var id int64
		err = db.QueryRow(ctx, `
			INSERT INTO enrolment_code (code_hash, kind, issuer_leaflab_user_id, board_id, issued_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING enrolment_code_id`,
			stored, kind, issuerUserID, boardID, now, expires).Scan(&id)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				continue // hash collision, draw again
			}
			return Issued{}, fmt.Errorf("store enrolment code: %w", err)
		}
		return Issued{ID: id, Code: code, ExpiresAt: expires}, nil
	}
	return Issued{}, errors.New("could not allocate a unique enrolment code")
}

// Validate checks a typed code. On success it returns the live row (not yet
// consumed; call Consume in the enrolling transaction). A wrong guess counts
// a failed attempt against every live code sharing its first group, and a
// code reaching MaxFailedAttempts is invalidated, so even its correct value
// is rejected afterwards. Failure counting uses db directly: pass a pool, or
// a transaction that is committed even when enrolment is refused.
func Validate(ctx context.Context, db DB, code string, now time.Time) (*Code, error) {
	norm := Normalize(code)
	lookup, stored := hashes(norm)
	if len(norm) != codeChars || lookup == "" {
		return nil, ErrInvalidCode
	}

	rows, err := db.Query(ctx, `
		SELECT enrolment_code_id, code_hash, kind, issuer_leaflab_user_id, board_id, expires_at
		FROM enrolment_code
		WHERE code_hash LIKE $1 || '.%'
		  AND consumed_at IS NULL AND invalidated_at IS NULL
		  AND expires_at > $2 AND failed_attempts < $3`,
		lookup, now, MaxFailedAttempts)
	if err != nil {
		return nil, fmt.Errorf("look up enrolment code: %w", err)
	}
	var live []int64
	var match *Code
	for rows.Next() {
		var c Code
		var hash string
		if err := rows.Scan(&c.ID, &hash, &c.Kind, &c.IssuerUserID, &c.BoardID, &c.ExpiresAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan enrolment code: %w", err)
		}
		live = append(live, c.ID)
		if hash == stored {
			cc := c
			match = &cc
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("look up enrolment code: %w", err)
	}

	if match != nil {
		return match, nil
	}
	for _, id := range live {
		if err := RecordFailure(ctx, db, id, now); err != nil {
			return nil, err
		}
	}
	return nil, ErrInvalidCode
}

// RecordFailure counts one failed attempt against a code (for example when
// the code matched but the enrolment itself was refused) and invalidates it
// at MaxFailedAttempts.
func RecordFailure(ctx context.Context, db DB, id int64, now time.Time) error {
	_, err := db.Exec(ctx, `
		UPDATE enrolment_code
		SET failed_attempts = failed_attempts + 1,
		    invalidated_at = CASE WHEN failed_attempts + 1 >= $2 THEN $3 ELSE invalidated_at END
		WHERE enrolment_code_id = $1`, id, MaxFailedAttempts, now)
	if err != nil {
		return fmt.Errorf("record enrolment failure: %w", err)
	}
	return nil
}

// ConsumedBy returns who issued an already used code. ok is false if the code
// was never consumed.
func ConsumedBy(ctx context.Context, db DB, code string) (issuerUserID int64, ok bool, err error) {
	lookup, stored := hashes(Normalize(code))
	if lookup == "" {
		return 0, false, nil
	}
	rows, err := db.Query(ctx, `
		SELECT issuer_leaflab_user_id FROM enrolment_code
		WHERE code_hash = $1 AND consumed_at IS NOT NULL`, stored)
	if err != nil {
		return 0, false, fmt.Errorf("look up used enrolment code: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&issuerUserID); err != nil {
			return 0, false, fmt.Errorf("scan used enrolment code: %w", err)
		}
		ok = true
	}
	return issuerUserID, ok, rows.Err()
}

// Consume marks the code used. It returns ErrInvalidCode if another enrolment
// consumed (or the lockout/expiry closed) it first, making each code single
// use even under concurrent enrolments.
func Consume(ctx context.Context, db DB, id int64, now time.Time) error {
	tag, err := db.Exec(ctx, `
		UPDATE enrolment_code SET consumed_at = $2
		WHERE enrolment_code_id = $1
		  AND consumed_at IS NULL AND invalidated_at IS NULL
		  AND expires_at > $2 AND failed_attempts < $3`, id, now, MaxFailedAttempts)
	if err != nil {
		return fmt.Errorf("consume enrolment code: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidCode
	}
	return nil
}

// RecordBoard notes which board used a code. Call it in the transaction that
// consumes the code.
func RecordBoard(ctx context.Context, db DB, id, boardID int64) error {
	if _, err := db.Exec(ctx, `UPDATE enrolment_code SET enrolled_board_id = $2 WHERE enrolment_code_id = $1`,
		id, boardID); err != nil {
		return fmt.Errorf("record enrolled board: %w", err)
	}
	return nil
}
