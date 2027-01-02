package conformance

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

type privacySample struct{ surface, data string }

type privacySurfaces struct {
	mu      sync.Mutex
	samples []privacySample
}

func (s *privacySurfaces) add(surface, data string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.samples = append(s.samples, privacySample{surface, data})
}

// The last ten digits catch national and international formats alike, with
// any mix of separators. Check both raw text and decoded URL/HTML text.
var privacyNumberRE = regexp.MustCompile(strings.Join(strings.Split(privacyNumber[len(privacyNumber)-10:], ""), `[\s\p{Zs}.()\[\]-]*`))

func privacyLeak(data string) string {
	for range 3 {
		if privacyNumberRE.MatchString(data) {
			return "tester number"
		}
		if strings.Contains(strings.ToLower(data), strings.ToLower(privacyLocation)) {
			return "tester location"
		}
		next := decodePrivacySurface(data)
		if next == data {
			break
		}
		data = next
	}
	return ""
}

// Decode individual escapes so an unrelated malformed escape does not hide a leak.
var privacyEscape = regexp.MustCompile(`%[0-9a-fA-F]{2}`)

func decodePrivacySurface(data string) string {
	data = strings.ReplaceAll(data, "+", " ")
	return html.UnescapeString(privacyEscape.ReplaceAllStringFunc(data, func(s string) string {
		decoded, _ := url.PathUnescape(s)
		return decoded
	}))
}

func (f *privacyFixture) capturePrivacyDatabase(t *testing.T) {
	t.Helper()
	for name, rows := range f.dbRows(t) {
		f.surfaces.add("database table name", name)
		for _, row := range rows {
			f.surfaces.add("database row", row)
		}
	}
}

func (f *privacyFixture) scanPrivacySurfaces(t *testing.T) {
	t.Helper()
	f.capturePrivacyDatabase(t)
	for _, request := range f.twilio.Requests() {
		f.surfaces.add("Twilio request address", request.Address)
		create := request.Method == http.MethodPost && strings.HasSuffix(request.Path, "/Calls.json")
		if create {
			require.True(t, reflect.DeepEqual(request.Form["To"], []string{privacyNumber}), "dial did not send only the authorized destination")
			require.Equal(t, []string{"false"}, request.Form["Record"])
		}
		for key, values := range request.Form {
			if create && key == "To" {
				continue // Only the authorized dial destination is exempt.
			}
			f.surfaces.add("Twilio request form", fmt.Sprint(key, " ", values))
		}
	}
	f.surfaces.add("process logs", f.output.String())
	f.surfaces.mu.Lock()
	defer f.surfaces.mu.Unlock()
	for _, sample := range f.surfaces.samples {
		if leak := privacyLeak(sample.data); leak != "" {
			t.Errorf("privacy leak: %s in %s", leak, sample.surface)
		}
	}
}

// Enumerate user tables instead of freezing the current schema in the test.
func (f *privacyFixture) dbRows(t *testing.T) map[string][]string {
	t.Helper()
	ctx := t.Context()
	// Release the schema query before scanning any table with the same pool.
	tables, err := f.db.Pool.Query(ctx, `SELECT n.nspname, c.relname FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p', 'm') AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp_%'`)
	require.NoError(t, err)
	names, err := pgx.CollectRows(tables, func(row pgx.CollectableRow) (pgx.Identifier, error) {
		var schema, table string
		err := row.Scan(&schema, &table)
		return pgx.Identifier{schema, table}, err
	})
	require.NoError(t, err)
	require.NotEmpty(t, names)
	data := make(map[string][]string, len(names))
	for _, name := range names {
		qualified := name.Sanitize()
		rows, err := f.db.Pool.Query(ctx, fmt.Sprintf(`SELECT to_jsonb(t)::text FROM %s AS t ORDER BY 1`, qualified))
		require.NoError(t, err)
		data[qualified], err = pgx.CollectRows(rows, pgx.RowTo[string])
		require.NoError(t, err)
	}
	return data
}

func samePrivacyRows(a, b map[string][]string) bool { return reflect.DeepEqual(a, b) }

func TestPrivacyScannerFormats(t *testing.T) {
	for _, data := range []string{
		privacyNumber, "12025550147", "2025550147", "+1 (202) 555-0147", "+1 [202] 555 0147", "1.202.555.0147",
		"%2B1%20%28202%29%20555%2D0147", "bad=%ZZ&n=%32%30%32%35%35%35%30%31%34%37",
		"+1&nbsp;(202)&nbsp;555&#8239;0147",
		"Example+Bluff", "example%2520bluff", "Example&#32;Bluff",
	} {
		require.NotEmpty(t, privacyLeak(data), "missed synthetic leak format %q", data)
	}
	require.Empty(t, privacyLeak("+12025550169, the originating test number"))
}
