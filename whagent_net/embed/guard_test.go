package embed

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// guardTestHandler marks reached when a request gets past SameOrigin.
func guardTestHandler(reached *bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*reached = true
		w.WriteHeader(http.StatusNoContent)
	})
}

// TestGuardSameOrigin checks which browser requests SameOrigin admits. A
// sibling subdomain is same-site, so it must be refused on Origin alone.
func TestGuardSameOrigin(t *testing.T) {
	cases := []struct {
		name    string
		target  string
		headers map[string][]string
		want    bool
	}{
		{
			name:   "same origin over http",
			target: "http://example.com/assistant/send",
			headers: map[string][]string{
				"Origin":         {"http://example.com"},
				"Sec-Fetch-Site": {"same-origin"},
			},
			want: true,
		},
		{
			name:   "same origin over https",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin":         {"https://example.com"},
				"Sec-Fetch-Site": {"same-origin"},
			},
			want: true,
		},
		{
			name:   "older browser without Fetch-Metadata, exact Origin",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin": {"https://example.com"},
			},
			want: true,
		},
		{
			name:   "sibling subdomain, same-site fetch",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin":         {"https://app.example.com"},
				"Sec-Fetch-Site": {"same-site"},
			},
			want: false,
		},
		{
			name:   "sibling subdomain, Origin only",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin": {"https://app.example.com"},
			},
			want: false,
		},
		{
			name:   "cross-site fetch",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin":         {"https://evil.test"},
				"Sec-Fetch-Site": {"cross-site"},
			},
			want: false,
		},
		{
			name:   "user-typed navigation with exact Origin",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin":         {"https://example.com"},
				"Sec-Fetch-Site": {"none"},
			},
			want: false,
		},
		{
			name:   "no Origin header",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Sec-Fetch-Site": {"same-origin"},
			},
			want: false,
		},
		{
			name:   "Origin sent twice",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin": {"https://example.com", "https://example.com"},
			},
			want: false,
		},
		{
			name:   "opaque null Origin",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin": {"null"},
			},
			want: false,
		},
		{
			name:   "same host on another port",
			target: "http://example.com/assistant/send",
			headers: map[string][]string{
				"Origin": {"http://example.com:8080"},
			},
			want: false,
		},
		{
			name:   "second Sec-Fetch-Site is cross-site",
			target: "https://example.com/assistant/send",
			headers: map[string][]string{
				"Origin":         {"https://example.com"},
				"Sec-Fetch-Site": {"same-origin", "cross-site"},
			},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.target, nil)
			for k, v := range tc.headers {
				r.Header[k] = v
			}
			reached := false
			rec := httptest.NewRecorder()
			SameOrigin(guardTestHandler(&reached)).ServeHTTP(rec, r)

			if tc.want {
				if rec.Code != http.StatusNoContent || !reached {
					t.Errorf("status %d, reached %t; want admitted", rec.Code, reached)
				}
				return
			}
			if rec.Code != http.StatusForbidden || reached {
				t.Errorf("status %d, reached %t; want 403 and handler not reached", rec.Code, reached)
			}
		})
	}
}

// TestGuardRequestOrigin checks how requestOrigin reads the scheme and host
// behind a TLS-terminating proxy. Every refusal here must be a 403, never a pass.
func TestGuardRequestOrigin(t *testing.T) {
	cases := []struct {
		name   string
		target string
		host   string // overrides r.Host when set, as a proxy that rewrites Host would
		proto  string // X-Forwarded-Proto, when set
		origin string
		want   bool
	}{
		{
			name:   "proxy forwards https and browser Origin matches",
			target: "http://example.com/assistant/send",
			proto:  "https",
			origin: "https://example.com",
			want:   true,
		},
		{
			name:   "proxy does not forward the scheme, fails closed",
			target: "http://example.com/assistant/send",
			origin: "https://example.com",
			want:   false,
		},
		{
			name:   "forged X-Forwarded-Proto cannot admit a foreign origin",
			target: "http://example.com/assistant/send",
			proto:  "https",
			origin: "https://evil.test",
			want:   false,
		},
		{
			name:   "appended X-Forwarded-Proto values fail closed",
			target: "http://example.com/assistant/send",
			proto:  "http, https",
			origin: "https://example.com",
			want:   false,
		},
		{
			name:   "proxy rewrites Host to the upstream, fails closed",
			target: "http://example.com/assistant/send",
			host:   "backend:8080",
			proto:  "https",
			origin: "https://example.com",
			want:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.target, nil)
			if tc.host != "" {
				r.Host = tc.host
			}
			if tc.proto != "" {
				r.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Sec-Fetch-Site", "same-origin")

			reached := false
			rec := httptest.NewRecorder()
			SameOrigin(guardTestHandler(&reached)).ServeHTTP(rec, r)

			if tc.want {
				if rec.Code != http.StatusNoContent || !reached {
					t.Errorf("status %d, reached %t; want admitted", rec.Code, reached)
				}
				return
			}
			if rec.Code != http.StatusForbidden || reached {
				t.Errorf("status %d, reached %t; want 403 and handler not reached", rec.Code, reached)
			}
		})
	}
}
