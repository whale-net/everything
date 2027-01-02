package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGenerationCost_RequestsGenerationEndpointAndReturnsCost(t *testing.T) {
	var gotMethod, gotPath, gotID, gotAuth string
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotID = r.URL.Query().Get("id")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":{"id":"gen/one?two&three","total_cost":0.0042}}`))
	}))
	defer srv.Close()

	c := NewClient("test-key", srv.URL+"/api/v1")
	cost, err := c.GenerationCost(context.Background(), "gen/one?two&three")
	if err != nil {
		t.Fatalf("GenerationCost: %v", err)
	}
	if cost == nil {
		t.Fatal("GenerationCost returned nil cost for an available total_cost")
	}
	if *cost != 0.0042 {
		t.Errorf("cost = %v, want 0.0042", *cost)
	}
	if gotMethod != http.MethodGet {
		t.Errorf("method = %q, want GET", gotMethod)
	}
	if gotPath != "/api/v1/generation" {
		t.Errorf("path = %q, want /api/v1/generation", gotPath)
	}
	if gotID != "gen/one?two&three" {
		t.Errorf("id query = %q, want the generation id preserved through escaping", gotID)
	}
	if gotAuth != "Bearer test-key" {
		t.Errorf("Authorization = %q, want Bearer test-key", gotAuth)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("server saw %d requests, want 1", got)
	}
}

func TestGenerationCost_ReportedZeroIsZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":{"total_cost":0}}`))
	}))
	defer srv.Close()

	c := NewClient("k", srv.URL)
	cost, err := c.GenerationCost(context.Background(), "gen-zero")
	if err != nil {
		t.Fatalf("GenerationCost: %v", err)
	}
	if cost == nil {
		t.Fatal("a reported 0 cost must be returned as 0, not nil")
	}
	if *cost != 0 {
		t.Errorf("cost = %v, want 0", *cost)
	}
}

func TestGenerationCost_UnavailableReturnsNilNoError(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"404", http.StatusNotFound, `{"error":{"message":"Generation not found"}}`},
		{"missing data", http.StatusOK, `{}`},
		{"null data", http.StatusOK, `{"data":null}`},
		{"missing total_cost", http.StatusOK, `{"data":{"id":"gen"}}`},
		{"null total_cost", http.StatusOK, `{"data":{"total_cost":null}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&hits, 1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			cost, err := NewClient("k", srv.URL).GenerationCost(context.Background(), "gen-unavailable")
			if err != nil {
				t.Fatalf("GenerationCost: unexpected error %v", err)
			}
			if cost != nil {
				t.Errorf("cost = %v, want nil (not available yet)", *cost)
			}
			if got := atomic.LoadInt32(&hits); got != 1 {
				t.Errorf("server saw %d requests, want 1 (no retries)", got)
			}
		})
	}
}

func TestGenerationCost_RateLimitedReturnsRecognisableErrorWithRetryAfter(t *testing.T) {
	t.Run("delay seconds", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`{"error":{"message":"rate limited secret-body"}}`))
		}))
		defer srv.Close()

		_, err := NewClient("k", srv.URL).GenerationCost(context.Background(), "gen-limited")
		var rateErr *RateLimitError
		if !errors.As(err, &rateErr) {
			t.Fatalf("error = %v (%T), want *RateLimitError", err, err)
		}
		if rateErr.RetryAfter != 7*time.Second {
			t.Errorf("RetryAfter = %s, want 7s", rateErr.RetryAfter)
		}
		if strings.Contains(err.Error(), "secret-body") {
			t.Errorf("error leaks the response body: %v", err)
		}
		if got := atomic.LoadInt32(&hits); got != 1 {
			t.Errorf("server saw %d requests, want 1 (rate limit must not be retried inside the client)", got)
		}
	})

	t.Run("http date", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", time.Now().Add(30*time.Second).UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		_, err := NewClient("k", srv.URL).GenerationCost(context.Background(), "gen-limited")
		var rateErr *RateLimitError
		if !errors.As(err, &rateErr) {
			t.Fatalf("error = %v (%T), want *RateLimitError", err, err)
		}
		if rateErr.RetryAfter < 20*time.Second || rateErr.RetryAfter > 31*time.Second {
			t.Errorf("RetryAfter = %s, want roughly 30s from the HTTP date", rateErr.RetryAfter)
		}
	})

	t.Run("no header", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		_, err := NewClient("k", srv.URL).GenerationCost(context.Background(), "gen-limited")
		var rateErr *RateLimitError
		if !errors.As(err, &rateErr) {
			t.Fatalf("error = %v (%T), want *RateLimitError", err, err)
		}
		if rateErr.RetryAfter != 0 {
			t.Errorf("RetryAfter = %s, want 0 when the header is absent", rateErr.RetryAfter)
		}
	})
}

func TestGenerationCost_ServerErrorDoesNotLeakBodyOrRetry(t *testing.T) {
	const secret = "secret-provider-body-token"
	for _, status := range []int{http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run(fmt.Sprintf("%d", status), func(t *testing.T) {
			var hits int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&hits, 1)
				w.WriteHeader(status)
				w.Write([]byte(`{"error":{"message":"` + secret + `"}}`))
			}))
			defer srv.Close()

			cost, err := NewClient("k", srv.URL).GenerationCost(context.Background(), "gen-broken")
			if err == nil {
				t.Fatal("GenerationCost: want an error for a 5xx response")
			}
			if cost != nil {
				t.Errorf("cost = %v, want nil on error", *cost)
			}
			var rateErr *RateLimitError
			if errors.As(err, &rateErr) {
				t.Errorf("5xx error must not be classified as *RateLimitError")
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaks the response body: %v", err)
			}
			if got := atomic.LoadInt32(&hits); got != 1 {
				t.Errorf("server saw %d requests, want 1 (no client retries)", got)
			}
		})
	}
}

func TestGenerationCost_InvalidJSONIsErrorWithoutLeakingBody(t *testing.T) {
	const secret = "secret-invalid-json-body"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":{"note":"` + secret + `"`)) // truncated
	}))
	defer srv.Close()

	cost, err := NewClient("k", srv.URL).GenerationCost(context.Background(), "gen-bad-json")
	if err == nil {
		t.Fatal("GenerationCost: want an error for malformed JSON")
	}
	if cost != nil {
		t.Errorf("cost = %v, want nil on error", *cost)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error leaks the response body: %v", err)
	}
}

func TestGenerationCost_TransportFailureIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
	}))
	srv.Close() // closed before the call

	cost, err := NewClient("k", srv.URL).GenerationCost(context.Background(), "gen-down")
	if err == nil {
		t.Fatal("GenerationCost: want an error when the server is unreachable")
	}
	if cost != nil {
		t.Errorf("cost = %v, want nil on error", *cost)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name string
		raw  string
		want time.Duration
	}{
		{"empty", "", 0},
		{"seconds", "12", 12 * time.Second},
		{"zero seconds", "0", 0},
		{"negative seconds", "-5", 0},
		{"garbage", "soon", 0},
		{"future http date", now.Add(45 * time.Second).Format(http.TimeFormat), 45 * time.Second},
		{"past http date", now.Add(-45 * time.Second).Format(http.TimeFormat), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseRetryAfter(tc.raw, now); got != tc.want {
				t.Errorf("parseRetryAfter(%q) = %s, want %s", tc.raw, got, tc.want)
			}
		})
	}
}
