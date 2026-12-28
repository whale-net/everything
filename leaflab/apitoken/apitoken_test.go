package apitoken

import "testing"

func TestIsAPIToken_OpaqueVersusJWT(t *testing.T) {
	cases := []struct {
		name   string
		bearer string
		want   bool
	}{
		{"empty", "", false},
		{"hex token", "9f2c0a4e7b1d3c5e8f0a2b4c6d8e0f1a2b3c4d5e6f708192a3b4c5d6e7f80910", true},
		{"jwt", "aaa.bbb.ccc", false},
		{"two segments", "aaa.bbb", true},
		{"empty segment", "aaa..ccc", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAPIToken(tc.bearer); got != tc.want {
				t.Fatalf("IsAPIToken(%q) = %v, want %v", tc.bearer, got, tc.want)
			}
		})
	}
}
