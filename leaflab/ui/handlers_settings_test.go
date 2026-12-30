package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestHandleSettings_RendersSelectWithCurrentAndDefault(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "Asia/Kathmandu"},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	app.handleSettings(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<select`,
		`<option value="">Use default (UTC)</option>`,
		`<option value="UTC">UTC</option>`,
		`<option value="Asia/Kathmandu" selected>Asia/Kathmandu</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered page, got %q", want, body)
		}
	}
}

func TestHandleSetUserTimeZone_Set(t *testing.T) {
	fake := &fakeLeafLabAPIClient{}
	app := &App{api: &LeafLabClient{api: fake}}

	form := url.Values{"time_zone": {"America/New_York"}}
	req := httptest.NewRequest(http.MethodPost, "/settings/time-zone", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()

	app.handleSetUserTimeZone(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/settings?saved=1" {
		t.Errorf("Location = %q, want /settings?saved=1", loc)
	}
	if len(fake.setTimeZoneReqs) != 1 || fake.setTimeZoneReqs[0].GetTimeZone() != "America/New_York" {
		t.Fatalf("SetUserTimeZone calls = %v, want [America/New_York]", fake.setTimeZoneReqs)
	}
}

func TestHandleSetUserTimeZone_Clear(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "Europe/London"},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	form := url.Values{"time_zone": {""}}
	req := httptest.NewRequest(http.MethodPost, "/settings/time-zone", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()

	app.handleSetUserTimeZone(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body.String())
	}
	if len(fake.setTimeZoneReqs) != 1 || fake.setTimeZoneReqs[0].GetTimeZone() != "" {
		t.Fatalf("SetUserTimeZone calls = %v, want empty string", fake.setTimeZoneReqs)
	}
}

func TestHandleSetUserTimeZone_InvalidArgumentShowsMessageAndKeepsSaved(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/Chicago"},
		setTimeZoneErr:   status.Error(codes.InvalidArgument, "unknown time zone: Mars/Olympus_Mons"),
	}
	app := &App{api: &LeafLabClient{api: fake}}

	form := url.Values{"time_zone": {"Mars/Olympus_Mons"}}
	req := httptest.NewRequest(http.MethodPost, "/settings/time-zone", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()

	app.handleSetUserTimeZone(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"unknown time zone: Mars/Olympus_Mons",
		`<option value="America/Chicago" selected>America/Chicago</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered page, got %q", want, body)
		}
	}
}
