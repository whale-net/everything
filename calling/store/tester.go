package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ErrTesterHasEntry is returned when the tester already has a current entry.
var ErrTesterHasEntry = errors.New("calling/store: tester already has a current entry")

// testerColumns lists tester_entry's columns in scanTesterEntry's order.
const testerColumns = `id, tester_iss, tester_sub, agreed_at, wording_version,
	added_by_iss, added_by_sub, ended_at`

// AddTesterEntry records a new current entry for a tester. It fails if the
// tester already has one.
func (s *Store) AddTesterEntry(ctx context.Context, e TesterEntry) (TesterEntry, error) {
	if e.Tester.Iss == "" || e.Tester.Sub == "" || e.AddedBy.Iss == "" || e.AddedBy.Sub == "" ||
		e.WordingVersion == "" || e.AgreedAt.IsZero() {
		return TesterEntry{}, ErrIncompleteRecord
	}
	if e.ID == uuid.Nil {
		e.ID = uuid.New()
	}
	row := s.pool.QueryRow(ctx, `
		INSERT INTO tester_entry (
			id, tester_iss, tester_sub, agreed_at, wording_version, added_by_iss, added_by_sub)
		SELECT $1::uuid, $2::text, $3::text, $4::timestamptz, $5::text, $6::text, $7::text
		WHERE NOT EXISTS (
			SELECT 1 FROM tester_entry WHERE tester_iss = $2 AND tester_sub = $3 AND ended_at IS NULL)
		RETURNING `+testerColumns,
		e.ID, e.Tester.Iss, e.Tester.Sub, e.AgreedAt, e.WordingVersion, e.AddedBy.Iss, e.AddedBy.Sub)
	created, err := scanTesterEntry(row)
	if errors.Is(err, ErrNotFound) {
		return TesterEntry{}, ErrTesterHasEntry
	}
	if err != nil {
		return TesterEntry{}, fmt.Errorf("calling/store: add tester entry: %w", err)
	}
	return created, nil
}

// EndTesterEntry ends the tester's current entry. The row is kept.
func (s *Store) EndTesterEntry(ctx context.Context, tester Identity, endedAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE tester_entry SET ended_at = $3
		WHERE tester_iss = $1 AND tester_sub = $2 AND ended_at IS NULL`,
		tester.Iss, tester.Sub, endedAt)
	if err != nil {
		return fmt.Errorf("calling/store: end tester entry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CurrentTesterEntry returns the tester's entry with no end time, or
// ErrNotFound.
func (s *Store) CurrentTesterEntry(ctx context.Context, tester Identity) (TesterEntry, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+testerColumns+` FROM tester_entry
		WHERE tester_iss = $1 AND tester_sub = $2 AND ended_at IS NULL`,
		tester.Iss, tester.Sub)
	e, err := scanTesterEntry(row)
	if err != nil {
		return TesterEntry{}, err
	}
	return e, nil
}

// TesterEntryByID returns one tester entry by its own id, or ErrNotFound.
func (s *Store) TesterEntryByID(ctx context.Context, id uuid.UUID) (TesterEntry, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+testerColumns+` FROM tester_entry WHERE id = $1`, id)
	return scanTesterEntry(row)
}

// ListTesterEntries returns every tester entry: current entries first, then
// the most recent agreement first. Ended entries stay in the list.
func (s *Store) ListTesterEntries(ctx context.Context) ([]TesterEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+testerColumns+` FROM tester_entry
		ORDER BY (ended_at IS NULL) DESC, agreed_at DESC, id`)
	if err != nil {
		return nil, fmt.Errorf("calling/store: list tester entries: %w", err)
	}
	defer rows.Close()

	var out []TesterEntry
	for rows.Next() {
		e, err := scanTesterEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("calling/store: scan tester entry: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calling/store: list tester entries: %w", err)
	}
	return out, nil
}

// scanTesterEntry reads one row selected with testerColumns. A no-row result
// is ErrNotFound.
func scanTesterEntry(row interface {
	Scan(dest ...any) error
}) (TesterEntry, error) {
	var e TesterEntry
	err := row.Scan(
		&e.ID, &e.Tester.Iss, &e.Tester.Sub, &e.AgreedAt, &e.WordingVersion,
		&e.AddedBy.Iss, &e.AddedBy.Sub, &e.EndedAt,
	)
	if err != nil {
		return TesterEntry{}, notFound(err)
	}
	return e, nil
}
