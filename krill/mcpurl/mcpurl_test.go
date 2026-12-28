package mcpurl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testBase = "https://krill-mcp.example.com"

func newTestResolver(t *testing.T, base string) *Resolver {
	t.Helper()
	r, err := New(base)
	require.NoError(t, err)
	return r
}

func TestParseFilter_Valid(t *testing.T) {
	for query, want := range map[string]struct {
		personas []string
		readOnly bool
		query    string
	}{
		"":                                        {nil, false, ""},
		"personas=spec":                           {[]string{"spec"}, false, "personas=spec"},
		"personas=work,design":                    {[]string{"design", "work"}, false, "personas=design,work"},
		"personas=work,work,design,work":          {[]string{"design", "work"}, false, "personas=design,work"},
		"personas=spec,design,work,ops":           {[]string{"design", "ops", "spec", "work"}, false, "personas=design,ops,spec,work"},
		"mode=readonly":                           {nil, true, "mode=readonly"},
		"personas=ops&mode=readonly":              {[]string{"ops"}, true, "mode=readonly&personas=ops"},
		"mode=readonly&personas=ops":              {[]string{"ops"}, true, "mode=readonly&personas=ops"},
		"%70ersonas=%73pec%2Cops&mode=%72eadonly": {[]string{"ops", "spec"}, true, "mode=readonly&personas=ops,spec"},
	} {
		t.Run(query, func(t *testing.T) {
			f, err := ParseFilter(query)
			require.NoError(t, err)
			assert.Equal(t, want.personas, f.Personas())
			assert.Equal(t, want.readOnly, f.ReadOnly())
			assert.Equal(t, want.query, f.Query())
		})
	}
}

// invalidFilterQueries maps each invalid query to the part its error names.
var invalidFilterQueries = map[string]string{
	"personas=admin":               `"admin"`,
	"personas=spec,admin":          `"admin"`,
	"personas=Spec":                `"Spec"`,
	"personas=spec, ops":           `" ops"`,
	"personas=spec+ops":            `"spec ops"`,
	"mode=readwrite":               `"readwrite"`,
	"mode=ReadOnly":                `"ReadOnly"`,
	"mode=readonly,readonly":       `"readonly,readonly"`,
	"personas=":                    `"personas"`,
	"personas":                     `"personas"`,
	"mode=":                        `"mode"`,
	"mode":                         `"mode"`,
	"personas=spec,":               `empty persona`,
	"personas=,spec":               `empty persona`,
	"personas=spec,,ops":           `empty persona`,
	"personas=,":                   `empty persona`,
	"personas=spec&personas=ops":   `repeated parameter "personas"`,
	"personas=spec&personas=spec":  `repeated parameter "personas"`,
	"personas=spec&%70ersonas=ops": `repeated parameter "personas"`,
	"mode=readonly&mode=readonly":  `repeated parameter "mode"`,
	"persona=spec":                 `"persona"`,
	"Personas=spec":                `"Personas"`,
	"mode=readonly&debug=1":        `"debug"`,
	"=spec":                        `unknown parameter ""`,
	"personas=%zz":                 `"%zz"`,
	"personas=spec%2":              `"spec%2"`,
	"%zz=spec":                     `"%zz"`,
	"personas=spec;mode=readonly":  `"spec;mode=readonly"`,
	"personas=spec&":               `empty query parameter`,
	"&":                            `empty query parameter`,
}

func TestParseFilter_InvalidNamesThePart(t *testing.T) {
	for query, part := range invalidFilterQueries {
		t.Run(query, func(t *testing.T) {
			f, err := ParseFilter(query)
			require.ErrorContains(t, err, part)
			assert.Equal(t, Filter{}, f)
		})
	}
}

// Every filter has its own canonical URL, and that URL resolves back to it.
func TestCanonical_EveryFilterIsDistinctAndRoundTrips(t *testing.T) {
	r := newTestResolver(t, testBase)
	seen := map[string]bool{}
	for bits := uint8(0); bits < 1<<len(slugs); bits++ {
		for _, readOnly := range []bool{false, true} {
			f := Filter{personas: bits, readOnly: readOnly}
			canonical := r.Canonical(f)
			assert.False(t, seen[canonical], "%s names two filters", canonical)
			seen[canonical] = true

			got, err := r.Resolve(canonical)
			require.NoError(t, err)
			assert.Equal(t, Target{Kind: KindBound, Filter: f, URL: canonical}, got)
		}
	}
	assert.Len(t, seen, 32)
}

func TestResolve_EquivalentSpellingsShareOneURL(t *testing.T) {
	r := newTestResolver(t, testBase)
	for want, spellings := range map[string][]string{
		testBase + "/mcp": {
			testBase + "/mcp",
			"HTTPS://Krill-MCP.Example.COM/mcp",
			testBase + ":443/mcp",
			testBase + ":/mcp",
			testBase + "/%6Dcp",
			testBase + "/mcp?",
		},
		testBase + "/mcp?mode=readonly&personas=design,work": {
			testBase + "/mcp?personas=design,work&mode=readonly",
			testBase + "/mcp?mode=readonly&personas=work,design",
			testBase + "/mcp?mode=readonly&personas=work,design,work",
			testBase + "/mcp?mode=readonly&personas=work%2Cdesign",
			testBase + "/mcp?%6Dode=readonly&personas=%64esign%2cwork",
		},
	} {
		for _, spelling := range spellings {
			t.Run(spelling, func(t *testing.T) {
				got, err := r.Resolve(spelling)
				require.NoError(t, err)
				assert.Equal(t, KindBound, got.Kind)
				assert.Equal(t, want, got.URL)
			})
		}
	}
}

func TestResolve_Unbound(t *testing.T) {
	r := newTestResolver(t, testBase)
	for _, resource := range []string{
		"", testBase, testBase + "/", testBase + ":443", "HTTPS://KRILL-MCP.example.com/",
	} {
		t.Run(resource, func(t *testing.T) {
			got, err := r.Resolve(resource)
			require.NoError(t, err)
			assert.Equal(t, Target{Kind: KindUnbound}, got)
		})
	}
}

func TestResolve_Invalid(t *testing.T) {
	r := newTestResolver(t, testBase)
	resources := []string{
		"https://other.example.com/mcp",
		"https://krill-mcp.example.com.evil.example/mcp",
		"http://krill-mcp.example.com/mcp",
		testBase + ":8443/mcp",
		"https://\u212Arill-mcp.example.com/mcp", // Kelvin sign, folds to "k"
		testBase + "/mcp#",
		testBase + "/mcp#frag",
		testBase + "/mcp/spec#frag",
		testBase + "#",
		testBase + "/mcp/spec", testBase + "/mcp/design", testBase + "/mcp/work", testBase + "/mcp/ops",
		"https://user@krill-mcp.example.com/mcp",
		"https://user:pw@krill-mcp.example.com/mcp",
		"https://@krill-mcp.example.com/mcp",
		testBase + "/mcp/spec?mode=readonly",
		testBase + "/mcp/spec?",
		testBase + "/?mode=readonly",
		testBase + "?mode=readonly",
		testBase + "/mcp/",
		testBase + "//mcp",
		testBase + "/x/../mcp",
		testBase + "/mcp/spec/",
		testBase + "/mcp%2Fspec",
		testBase + "/mcp/admin",
		testBase + "/mcp/Spec",
		testBase + "/MCP",
		testBase + "/mcpx",
		testBase + "/api",
		"/mcp",
		"krill-mcp.example.com/mcp",
		"https:krill-mcp.example.com/mcp",
		"ftp://krill-mcp.example.com/mcp",
		"https:///mcp",
		"://",
		" ",
		testBase + "/%zz",
	}
	for query := range invalidFilterQueries {
		resources = append(resources, testBase+"/mcp?"+query)
	}
	for _, resource := range resources {
		t.Run(resource, func(t *testing.T) {
			got, err := r.Resolve(resource)
			require.Error(t, err)
			assert.Equal(t, Target{}, got)
			assert.Equal(t, KindInvalid, got.Kind)
		})
	}
}

func TestNew_NormalisesBase(t *testing.T) {
	for base, want := range map[string]string{
		testBase:                            testBase + "/mcp",
		testBase + "/":                      testBase + "/mcp",
		"HTTPS://Krill-MCP.example.com:443": testBase + "/mcp",
		"http://localhost:8084":             "http://localhost:8084/mcp",
		"http://localhost:80":               "http://localhost/mcp",
		"http://[::1]:80":                   "http://[::1]/mcp",
		"https://example.com/krill/":        "https://example.com/krill/mcp",
	} {
		t.Run(base, func(t *testing.T) {
			r := newTestResolver(t, base)
			assert.Equal(t, want, r.Canonical(Filter{}))
			got, err := r.Resolve(want)
			require.NoError(t, err)
			assert.Equal(t, KindBound, got.Kind)
		})
	}
}

func TestResolve_BaseWithPathOwnsOnlyThatPath(t *testing.T) {
	r := newTestResolver(t, "https://example.com/krill")
	for resource, want := range map[string]Kind{
		"https://example.com/krill":          KindUnbound,
		"https://example.com/krill/":         KindUnbound,
		"https://example.com/krill/mcp/spec": KindInvalid,
		"https://example.com/":               KindInvalid,
		"https://example.com/mcp":            KindInvalid,
		"https://example.com/krillx/mcp":     KindInvalid,
	} {
		got, _ := r.Resolve(resource)
		assert.Equal(t, want, got.Kind, resource)
	}
}

func TestNew_RejectsUnusableBase(t *testing.T) {
	for _, base := range []string{
		"", "krill-mcp.example.com", "/mcp", "ftp://example.com", testBase + "?x=1", testBase + "?",
		testBase + "#x", "https://user@example.com", testBase + "/a%2Fb",
	} {
		_, err := New(base)
		assert.Error(t, err, base)
	}
}
