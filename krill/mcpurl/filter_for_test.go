package mcpurl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FilterFor builds the same filter ParseFilter reads from the URL it names.
func TestFilterFor_BuildsTheFilterItsQueryNames(t *testing.T) {
	r := newTestResolver(t, testBase)
	for _, tc := range []struct {
		personas []string
		readOnly bool
		query    string
	}{
		{nil, false, ""},
		{nil, true, "mode=readonly"},
		{[]string{"spec"}, false, "personas=spec"},
		{[]string{"work", "spec"}, false, "personas=spec,work"},
		{[]string{"design", "design"}, true, "mode=readonly&personas=design"},
		{[]string{"spec", "design", "work", "ops"}, true, "mode=readonly&personas=design,ops,spec,work"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			f, err := FilterFor(tc.personas, tc.readOnly)
			require.NoError(t, err)
			assert.Equal(t, tc.query, f.Query())

			parsed, err := ParseFilter(tc.query)
			require.NoError(t, err)
			assert.Equal(t, parsed, f)

			want := testBase + "/mcp"
			if tc.query != "" {
				want += "?" + tc.query
			}
			assert.Equal(t, want, r.Canonical(f))
		})
	}
}

// Anything but a set of the four tool sets, and read-only, is refused. Each
// case would otherwise slip through by being read as more than one parameter.
func TestFilterFor_RefusesAnythingButASetOfToolSets(t *testing.T) {
	for _, personas := range [][]string{
		{"admin"},
		{"Spec"},
		{""},
		{"spec", ""},
		{"spec,"},
		{"spec,,ops"},
		{"spec", "ops "},
		{"spec&personas=ops"},
		{"spec&mode=readonly"},
		{"spec,ops"},
		{"spec%2Cops"},
		{"spec;mode=readonly"},
		{"spec+ops"},
	} {
		f, err := FilterFor(personas, false)
		assert.Error(t, err, "%q", personas)
		assert.Equal(t, Filter{}, f, "%q", personas)
	}
}
