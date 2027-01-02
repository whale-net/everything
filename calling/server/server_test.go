package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthAnswersOK(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestGetEnvFallsBackWhenUnset(t *testing.T) {
	t.Setenv("CALLING_TEST_UNSET_KEY", "")
	if got := getEnv("CALLING_TEST_UNSET_KEY", ":8080"); got != ":8080" {
		t.Fatalf("getEnv fallback = %q, want %q", got, ":8080")
	}
}
