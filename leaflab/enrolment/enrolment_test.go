package enrolment

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestGenerate_ShapeAndUniqueness(t *testing.T) {
	re := regexp.MustCompile(`^[ABCDEFGHJKMNPQRSTUVWXYZ23456789]{5}-[ABCDEFGHJKMNPQRSTUVWXYZ23456789]{5}$`)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		c, err := Generate()
		if err != nil {
			t.Fatal(err)
		}
		if !re.MatchString(c) {
			t.Fatalf("code %q has the wrong shape", c)
		}
		seen[c] = true
	}
	if len(seen) < 199 {
		t.Fatalf("expected near-unique codes, got %d distinct of 200", len(seen))
	}
}

func TestNormalize_MatchesTypedForms(t *testing.T) {
	for _, in := range []string{"abcde-fghjk", " ABCDE FGHJK\n", "abcdefghjk", "AbCdE-fGhJk"} {
		if got := Normalize(in); got != "ABCDEFGHJK" {
			t.Errorf("Normalize(%q) = %q", in, got)
		}
	}
}

type enrolmentCaptureDB struct {
	queryRowArgs []any
	rowID        int64
}

func (d *enrolmentCaptureDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}

func (d *enrolmentCaptureDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query")
}

func (d *enrolmentCaptureDB) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	d.queryRowArgs = append([]any(nil), args...)
	return enrolmentCaptureRow{id: d.rowID}
}

type enrolmentCaptureRow struct {
	id int64
}

func (r enrolmentCaptureRow) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("scan %d destinations, want 1", len(dest))
	}
	p, ok := dest[0].(*int64)
	if !ok {
		return fmt.Errorf("scan destination %T, want *int64", dest[0])
	}
	*p = r.id
	return nil
}

func TestIssueStoresOnlyHashes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	db := &enrolmentCaptureDB{rowID: 17}
	issued, err := IssueWithID(ctx, db, KindEnrol, 42, nil, now)
	if err != nil {
		t.Fatalf("IssueWithID: %v", err)
	}
	if issued.ID != 17 {
		t.Fatalf("issued ID = %d, want 17", issued.ID)
	}
	if len(db.queryRowArgs) != 6 {
		t.Fatalf("INSERT args = %d, want 6", len(db.queryRowArgs))
	}
	stored, ok := db.queryRowArgs[0].(string)
	if !ok {
		t.Fatalf("code_hash arg = %T, want string", db.queryRowArgs[0])
	}
	_, want := hashes(Normalize(issued.Code))
	if stored != want {
		t.Errorf("stored code_hash = %q, want %q", stored, want)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}\.[0-9a-f]{64}$`).MatchString(stored) {
		t.Errorf("stored code_hash %q is not two SHA-256 hex digests", stored)
	}
	normalized := Normalize(issued.Code)
	for _, plain := range []string{issued.Code, normalized, normalized[:groupLen]} {
		if strings.Contains(stored, plain) {
			t.Errorf("stored code_hash %q contains plaintext %q", stored, plain)
		}
	}
	for i, arg := range db.queryRowArgs {
		s, ok := arg.(string)
		if !ok {
			continue
		}
		for _, plain := range []string{issued.Code, normalized} {
			if strings.Contains(s, plain) {
				t.Errorf("INSERT arg %d %q contains plaintext code %q", i, s, plain)
			}
		}
	}
}

func TestHashes_NoPlaintextAndStable(t *testing.T) {
	lookup, stored := hashes("ABCDEFGHJK")
	l2, s2 := hashes("ABCDEFGHJK")
	if lookup != l2 || stored != s2 {
		t.Fatal("hashes are not deterministic")
	}
	for _, s := range []string{lookup, stored} {
		if regexp.MustCompile(`ABCDE`).MatchString(s) {
			t.Fatalf("stored form %q contains plaintext", s)
		}
	}
	if _, other := hashes("ABCDEFGHJM"); other == stored {
		t.Fatal("different codes must hash differently")
	}
	if l, s := hashes("AB"); l != "" || s != "" {
		t.Fatal("short input must yield no hash")
	}
}
