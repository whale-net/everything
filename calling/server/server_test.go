package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthAnswersOK(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestCallingHealthBodyIsOK(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if got := rec.Body.String(); got != "ok\n" {
		t.Fatalf("GET /health body = %q, want %q", got, "ok\n")
	}
}

func TestCallingUnknownRouteIsNotFound(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /nope status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestCallingGetEnvUsesSetValue(t *testing.T) {
	t.Setenv("CALLING_TEST_SET_KEY", "127.0.0.1:9999")
	if got := getEnv("CALLING_TEST_SET_KEY", ":8080"); got != "127.0.0.1:9999" {
		t.Fatalf("getEnv set value = %q, want %q", got, "127.0.0.1:9999")
	}
}

func TestGetEnvFallsBackWhenUnset(t *testing.T) {
	t.Setenv("CALLING_TEST_UNSET_KEY", "")
	if got := getEnv("CALLING_TEST_UNSET_KEY", ":8080"); got != ":8080" {
		t.Fatalf("getEnv fallback = %q, want %q", got, ":8080")
	}
}
