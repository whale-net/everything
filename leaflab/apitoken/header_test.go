package apitoken

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHasURLCredential(t *testing.T) {
	cases := []struct {
		name string
		req  *http.Request
		want bool
	}{
		{"nil request", nil, false},
		{"nil url", &http.Request{}, false},
		{"no query", httptest.NewRequest(http.MethodGet, "/api/v1/export", nil), false},
		{"unrelated query", httptest.NewRequest(http.MethodGet, "/api/v1/export?location_id=1&format=csv", nil), false},
		{"token", httptest.NewRequest(http.MethodGet, "/api/v1/export?token=secret123", nil), true},
		{"access_token", httptest.NewRequest(http.MethodGet, "/api/v1/export?access_token=secret123", nil), true},
		{"api_key", httptest.NewRequest(http.MethodGet, "/api/v1/export?api_key=secret123", nil), true},
		{"key", httptest.NewRequest(http.MethodGet, "/api/v1/export?key=secret123", nil), true},
		{"authorization", httptest.NewRequest(http.MethodGet, "/api/v1/export?authorization=Bearer+secret123", nil), true},
		{"mixed case Token", httptest.NewRequest(http.MethodGet, "/api/v1/export?Token=secret123", nil), true},
		{"mixed case ACCESS_TOKEN", httptest.NewRequest(http.MethodGet, "/api/v1/export?ACCESS_TOKEN=secret123", nil), true},
		{"mixed case Api_Key", httptest.NewRequest(http.MethodGet, "/api/v1/export?Api_Key=secret123", nil), true},
		{"mixed case KeY", httptest.NewRequest(http.MethodGet, "/api/v1/export?KeY=secret123", nil), true},
		{"mixed case Authorization", httptest.NewRequest(http.MethodGet, "/api/v1/export?Authorization=secret123", nil), true},
		{"empty token param", httptest.NewRequest(http.MethodGet, "/api/v1/export?token=", nil), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasURLCredential(tc.req); got != tc.want {
				t.Fatalf("HasURLCredential() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestExtractBearerFromHeader(t *testing.T) {
	const secret = "super-secret-token-value-9f2c0a4e"

	t.Run("valid header", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/export", nil)
		r.Header.Set("Authorization", "Bearer "+secret)

		got, err := ExtractBearerFromHeader(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != secret {
			t.Fatalf("got %q, want %q", got, secret)
		}
	})

	t.Run("case-insensitive bearer scheme", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/export", nil)
		r.Header.Set("Authorization", "bearer "+secret)

		got, err := ExtractBearerFromHeader(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != secret {
			t.Fatalf("got %q, want %q", got, secret)
		}
	})

	t.Run("missing header", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/export", nil)

		got, err := ExtractBearerFromHeader(r)
		if !errors.Is(err, ErrMissingAuthorization) {
			t.Fatalf("err = %v, want %v", err, ErrMissingAuthorization)
		}
		if got != "" {
			t.Fatalf("got token %q, want empty", got)
		}
	})

	t.Run("nil request", func(t *testing.T) {
		got, err := ExtractBearerFromHeader(nil)
		if !errors.Is(err, ErrMissingAuthorization) {
			t.Fatalf("err = %v, want %v", err, ErrMissingAuthorization)
		}
		if got != "" {
			t.Fatalf("got token %q, want empty", got)
		}
	})

	t.Run("non-Bearer scheme", func(t *testing.T) {
		for _, authHeader := range []string{
			"Basic " + secret,
			"Token " + secret,
			secret,
			"Bearer ",
			"Bearer " + secret + " extra",
		} {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/export", nil)
			r.Header.Set("Authorization", authHeader)

			got, err := ExtractBearerFromHeader(r)
			if !errors.Is(err, ErrMissingAuthorization) {
				t.Fatalf("header %q: err = %v, want %v", authHeader, err, ErrMissingAuthorization)
			}
			if got != "" {
				t.Fatalf("header %q: got token %q, want empty", authHeader, got)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked secret token: %v", err)
			}
		}
	})

	t.Run("multiple authorization headers", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/export", nil)
		r.Header.Add("Authorization", "Bearer "+secret)
		r.Header.Add("Authorization", "Bearer other-token")

		got, err := ExtractBearerFromHeader(r)
		if !errors.Is(err, ErrMissingAuthorization) {
			t.Fatalf("err = %v, want %v", err, ErrMissingAuthorization)
		}
		if got != "" {
			t.Fatalf("got token %q, want empty", got)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret token: %v", err)
		}
	})

	t.Run("token only in URL query", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/export?token="+secret, nil)

		got, err := ExtractBearerFromHeader(r)
		if !errors.Is(err, ErrQueryTokenRejected) {
			t.Fatalf("err = %v, want %v", err, ErrQueryTokenRejected)
		}
		if got != "" {
			t.Fatalf("got token %q, want empty", got)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret token: %v", err)
		}
	})

	t.Run("token in both URL and header", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/export?token="+secret, nil)
		r.Header.Set("Authorization", "Bearer "+secret)

		got, err := ExtractBearerFromHeader(r)
		if !errors.Is(err, ErrQueryTokenRejected) {
			t.Fatalf("err = %v, want %v", err, ErrQueryTokenRejected)
		}
		if got != "" {
			t.Fatalf("got token %q, want empty", got)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret token: %v", err)
		}
	})

	t.Run("mixed-case query param names", func(t *testing.T) {
		for _, param := range []string{"Token", "ACCESS_TOKEN", "Api_Key", "Key", "Authorization"} {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/export?"+param+"="+secret, nil)
			r.Header.Set("Authorization", "Bearer "+secret)

			got, err := ExtractBearerFromHeader(r)
			if !errors.Is(err, ErrQueryTokenRejected) {
				t.Fatalf("param %q: err = %v, want %v", param, err, ErrQueryTokenRejected)
			}
			if got != "" {
				t.Fatalf("param %q: got token %q, want empty", param, got)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("param %q: error leaked secret token: %v", param, err)
			}
		}
	})
}

func TestRedactToken(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"no bearer token", "GET /api/v1/export 200 OK", "GET /api/v1/export 200 OK"},
		{"standard header", "Authorization: Bearer secret123", "Authorization: Bearer [REDACTED]"},
		{"lowercase bearer", "auth=bearer abc.def.ghi", "auth=bearer [REDACTED]"},
		{"mixed case bearer", "BeArEr tok_xyz_999", "BeArEr [REDACTED]"},
		{"multiple tokens", "first Bearer tok1 second bearer tok2", "first Bearer [REDACTED] second bearer [REDACTED]"},
		{"preserves surrounding text", "failed with Bearer s3cr3t in header", "failed with Bearer [REDACTED] in header"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactToken(tc.in)
			if got != tc.want {
				t.Fatalf("RedactToken(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
