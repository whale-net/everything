package main

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// commonTimeZones is the curated IANA time zone list offered on /settings.
var commonTimeZones = []string{
	"UTC",
	"Pacific/Honolulu",
	"America/Anchorage",
	"America/Los_Angeles",
	"America/Denver",
	"America/Chicago",
	"America/New_York",
	"America/Toronto",
	"America/Vancouver",
	"America/Sao_Paulo",
	"Europe/London",
	"Europe/Dublin",
	"Europe/Paris",
	"Europe/Berlin",
	"Europe/Madrid",
	"Europe/Rome",
	"Europe/Amsterdam",
	"Europe/Zurich",
	"Europe/Stockholm",
	"Europe/Warsaw",
	"Europe/Athens",
	"Africa/Cairo",
	"Africa/Johannesburg",
	"Asia/Dubai",
	"Asia/Kolkata",
	"Asia/Bangkok",
	"Asia/Singapore",
	"Asia/Hong_Kong",
	"Asia/Shanghai",
	"Asia/Tokyo",
	"Asia/Seoul",
	"Australia/Perth",
	"Australia/Adelaide",
	"Australia/Sydney",
	"Pacific/Auckland",
}

func timeZoneOptions(current string) []string {
	opts := slices.Clone(commonTimeZones)
	if current != "" && !slices.Contains(opts, current) {
		opts = append([]string{current}, opts...)
	}
	return opts
}

func settingsGRPCErrorMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
	if errors.As(err, &gs) {
		if st := gs.GRPCStatus(); st != nil && st.Message() != "" {
			return st.Message()
		}
	}
	return err.Error()
}

func isUnauthenticatedErr(err error) bool {
	var gs interface{ GRPCStatus() *status.Status }
	if errors.As(err, &gs) {
		if st := gs.GRPCStatus(); st != nil {
			return st.Code() == codes.Unauthenticated
		}
	}
	return false
}

// handleSetSetupAgentChanges serves "POST /settings/setup-agent-changes".
func (app *App) handleSetSetupAgentChanges(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	values := r.Form["enabled"]
	enabled := len(values) > 0 && values[len(values)-1] == "1"

	if _, err := app.api.SetSetupAgentChanges(r.Context(), enabled); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("SetSetupAgentChanges refused or failed", "enabled", enabled, "err", err)
		app.renderSettings(w, r, false, false, settingsGRPCErrorMessage(err))
		return
	}

	http.Redirect(w, r, "/settings?saved=setup-agent", http.StatusSeeOther)
}

// handleSettings serves "GET /settings".
func (app *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	savedParam := r.URL.Query().Get("saved")
	app.renderSettings(w, r, savedParam == "1", savedParam == "setup-agent", "")
}

// handleSetUserTimeZone serves "POST /settings/time-zone".
func (app *App) handleSetUserTimeZone(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	tz := strings.TrimSpace(r.FormValue("time_zone"))

	if _, err := app.api.SetUserTimeZone(r.Context(), tz); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("SetUserTimeZone refused or failed", "time_zone", tz, "err", err)
		app.renderSettings(w, r, false, false, settingsGRPCErrorMessage(err))
		return
	}

	http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
}

func (app *App) renderSettings(w http.ResponseWriter, r *http.Request, saved, setupAgentSaved bool, errMsg string) {
	user := htmxauth.GetUser(r.Context())

	var currentTZ string
	resp, err := app.api.GetUserSettings(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("GetUserSettings failed", "err", err)
		if errMsg == "" {
			errMsg = "Failed to load user settings."
		}
	} else {
		currentTZ = resp.GetTimeZone()
	}

	var setupAgentChangesEnabled bool
	setupResp, err := app.api.GetSetupAgentSettings(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("GetSetupAgentSettings failed", "err", err)
		if errMsg == "" {
			errMsg = "Failed to load setup-agent settings."
		}
	} else {
		setupAgentChangesEnabled = setupResp.GetSetupAgentChangesEnabled()
	}

	layoutData := components.LayoutData{
		Title:         "Settings",
		User:          user,
		SetupHelp:     app.setupHelpOffered(),
		SupportNotice: app.supportNotice(r.Context()),
	}
	d := pages.SettingsData{
		CurrentTimeZone:          currentTZ,
		TimeZones:                timeZoneOptions(currentTZ),
		Saved:                    saved,
		SetupAgentSaved:          setupAgentSaved,
		Error:                    errMsg,
		SetupAgentChangesEnabled: setupAgentChangesEnabled,
	}
	if renderErr := RenderTempl(w, r, "Settings", pages.Settings(layoutData, d)); renderErr != nil {
		app.log().Error("failed to render settings page", "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}
