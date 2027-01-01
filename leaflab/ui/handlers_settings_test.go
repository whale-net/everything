package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func settingsSetupAgentCheckbox(t *testing.T, body string) string {
	t.Helper()
	marker := `name="enabled" value="1"`
	start := strings.Index(body, marker)
	require.NotEqual(t, -1, start, "setup-agent checkbox missing from settings page")
	inputStart := strings.LastIndex(body[:start], "<input")
	require.NotEqual(t, -1, inputStart, "setup-agent checkbox input start missing")
	inputEnd := strings.Index(body[start:], ">")
	require.NotEqual(t, -1, inputEnd, "setup-agent checkbox input end missing")
	return body[inputStart : start+inputEnd+1]
}

func TestHandleSettings_SetupAgentToggleDefaultsOff(t *testing.T) {
	fake := &fakeLeafLabAPIClient{}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	app.handleSettings(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `action="/settings/setup-agent-changes"`)
	assert.Contains(t, body, `name="enabled" value="0"`)
	assert.NotContains(t, settingsSetupAgentCheckbox(t, body), "checked")
}

func TestHandleSettings_SetupAgentToggleReflectsEnabledAndSaved(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		setupAgentSettingsResp: &leaflabapipb.GetSetupAgentSettingsResponse{SetupAgentChangesEnabled: true},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings?saved=setup-agent", nil)
	app.handleSettings(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, settingsSetupAgentCheckbox(t, body), "checked")
	assert.Contains(t, body, "Setup agent setting saved.")
}

func TestHandleSetSetupAgentChanges_PostValues(t *testing.T) {
	cases := []struct {
		name string
		form url.Values
		want bool
	}{
		{"checkbox on after hidden off", url.Values{"enabled": {"0", "1"}}, true},
		{"checkbox off", url.Values{"enabled": {"0"}}, false},
		{"missing field is off", url.Values{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeLeafLabAPIClient{}
			app := &App{api: &LeafLabClient{api: fake}}

			req := httptest.NewRequest(http.MethodPost, "/settings/setup-agent-changes", strings.NewReader(tc.form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()

			app.handleSetSetupAgentChanges(rec, req)

			require.Equal(t, http.StatusSeeOther, rec.Code)
			assert.Equal(t, "/settings?saved=setup-agent", rec.Header().Get("Location"))
			require.Len(t, fake.setSetupAgentChangesReqs, 1)
			assert.Equal(t, tc.want, fake.setSetupAgentChangesReqs[0].GetEnabled())
		})
	}
}

func TestHandleSetSetupAgentChanges_RefusedShowsMessage(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		setSetupAgentChangesErr: status.Error(codes.PermissionDenied, "an agent cannot change the setup-agent change setting; use LeafLab's pages instead"),
	}
	app := &App{api: &LeafLabClient{api: fake}}

	form := url.Values{"enabled": {"1"}}
	req := httptest.NewRequest(http.MethodPost, "/settings/setup-agent-changes", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()

	app.handleSetSetupAgentChanges(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "an agent cannot change the setup-agent change setting")
	assert.NotContains(t, rec.Body.String(), "Setup agent setting saved.")
}

func TestHandleSettings_SetupAgentLoadFailureShowsMessage(t *testing.T) {
	fake := &fakeLeafLabAPIClient{setupAgentSettingsErr: errors.New("settings unavailable")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	app.handleSettings(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Failed to load setup-agent settings.")
	assert.Contains(t, rec.Body.String(), "<select")
}
