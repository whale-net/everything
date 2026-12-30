package apitoken

import "testing"

// Only a set ID that differs from the web UI's counts as a grant client.
func TestSeparateGrantClient(t *testing.T) {
	for _, tc := range []struct {
		name, grant, ui string
		want            bool
	}{
		{"unset", "", "leaflab-ui", false},
		{"both unset", "", "", false},
		{"the UI's own", "leaflab-ui", "leaflab-ui", false},
		{"separate", "leaflab-agent", "leaflab-ui", true},
	} {
		if got := SeparateGrantClient(tc.grant, tc.ui); got != tc.want {
			t.Errorf("%s: SeparateGrantClient(%q, %q) = %v, want %v", tc.name, tc.grant, tc.ui, got, tc.want)
		}
	}
}
