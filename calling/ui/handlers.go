package ui

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/libs/go/logging"
)

// loggerName is the logger the operator page reports failures under.
const loggerName = "calling/ui"

// Forms never carry a number, so nothing in a message can leak one.
const (
	msgIdentityUnreadable = "Your signed-in identity could not be read, so nothing was changed."
	msgNobodyRung         = "Nobody was rung: "
)

// handlePage renders the operator page: the tester list, the start-a-call
// form, the stop-all action and the call list.
func (a *App) handlePage(w http.ResponseWriter, r *http.Request) {
	a.renderState(w, r, "", "")
}

// handleAddTester adds one tester entry for the signed-in operator.
func (a *App) handleAddTester(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		a.renderState(w, r, "The form could not be read, so nothing was changed.", "")
		return
	}
	subject := strings.TrimSpace(r.PostFormValue("identity"))
	if subject == "" || strings.ContainsAny(subject, " \t\r\n") {
		a.renderState(w, r, "Enter the tester's whale-net identity, with no spaces in it.", "")
		return
	}
	agreedAt, ok := parseAgreedAt(r.PostFormValue("agreed_at"), a.now())
	if !ok {
		a.renderState(w, r, "Enter when the tester agreed, in the past.", "")
		return
	}
	version := strings.TrimSpace(r.PostFormValue("wording_version"))
	if !isWordingVersion(version) {
		a.renderState(w, r, "Choose the wording version the tester was given.", "")
		return
	}
	tester, ok := a.testerIdentity(subject)
	if !ok {
		a.renderState(w, r, "Calling's sign-in realm is not set, so a tester cannot be recorded.", "")
		return
	}
	by, ok := a.operatorIdentity(r)
	if !ok {
		a.renderState(w, r, msgIdentityUnreadable, "")
		return
	}

	_, err := a.store.AddTesterEntry(r.Context(), store.TesterEntry{
		Tester:         tester,
		AgreedAt:       agreedAt,
		WordingVersion: version,
		AddedBy:        by,
	})
	switch {
	case errors.Is(err, store.ErrTesterHasEntry):
		a.renderState(w, r, "That tester already has a current entry. End it before adding them again.", "")
	case err != nil:
		logging.Get(loggerName).Error("add tester entry", "error", err)
		a.renderState(w, r, "The tester could not be added, so nothing was changed.", "")
	default:
		a.renderState(w, r, "", "Tester added. They can be called while their entry is current.")
	}
}

// handleEndTester ends one tester entry through calling/callend, which also
// ends a call to that tester that is being dialled or still ringing.
func (a *App) handleEndTester(w http.ResponseWriter, r *http.Request) {
	entry, msg := a.testerEntryByID(r.Context(), r.PathValue("id"))
	if msg != "" {
		a.renderState(w, r, msg, "")
		return
	}
	if entry.EndedAt != nil {
		a.renderState(w, r, "That tester's entry has already ended.", "")
		return
	}
	if err := a.ender.EndTester(r.Context(), entry.Tester); err != nil {
		logging.Get(loggerName).Error("end tester", "error", err)
		a.renderState(w, r, "The tester could not be ended, so calling may still ring them.", "")
		return
	}
	a.renderState(w, r, "", "Tester ended. They can no longer be called until they are added again.")
}

// handleStartCall starts one test call through calling/dial with the form's
// key, so a double press gives one call and at most one dial.
func (a *App) handleStartCall(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		a.renderState(w, r, "The form could not be read, so nobody was rung.", "")
		return
	}
	startKey := strings.TrimSpace(r.PostFormValue("start_key"))
	if _, err := uuid.Parse(startKey); err != nil {
		a.renderState(w, r, "The start form's key is missing or not valid. Reload the page and try again.", "")
		return
	}
	roundName := strings.TrimSpace(r.PostFormValue("round_name"))
	if roundName == "" {
		a.renderState(w, r, "Enter a round name, so the call can be told apart from the others.", "")
		return
	}
	entry, msg := a.testerEntryByID(r.Context(), r.PostFormValue("tester_id"))
	if msg != "" {
		a.renderState(w, r, msg, "")
		return
	}
	if entry.EndedAt != nil {
		a.renderState(w, r, msgNobodyRung+store.ReasonNotOnTesterList+".", "")
		return
	}
	by, ok := a.operatorIdentity(r)
	if !ok {
		a.renderState(w, r, "Your signed-in identity could not be read, so nobody was rung.", "")
		return
	}

	call, err := a.dialer.StartTestCall(r.Context(), dial.StartTestCallInput{
		Tester:    entry.Tester,
		StartedBy: by,
		RoundName: roundName,
		StartKey:  startKey,
	})
	var refusal *dial.Refusal
	switch {
	case errors.As(err, &refusal):
		a.renderState(w, r, msgNobodyRung+refusal.Reason+".", "")
	case errors.Is(err, dial.ErrNotConfigured):
		a.renderState(w, r, "Calling is not set up to dial, so nobody was rung.", "")
	case err != nil:
		logging.Get(loggerName).Error("start test call", "error", err)
		a.renderState(w, r, "The call could not be started. Check the call list before trying again.", "")
	default:
		a.renderState(w, r, "", startNotice(call))
	}
}

// handleStopAll stops all calling through calling/callend and lists the calls
// that could not be confirmed as ended.
func (a *App) handleStopAll(w http.ResponseWriter, r *http.Request) {
	by, ok := a.operatorIdentity(r)
	if !ok {
		a.renderState(w, r, "Your signed-in identity could not be read, so calling was not stopped.", "")
		return
	}
	res, err := a.ender.StopAll(r.Context(), by)
	if err != nil {
		logging.Get(loggerName).Error("stop all calling", "error", err)
		a.renderState(w, r, "Calling could not be stopped. Check the call list, then try again.", "")
		return
	}
	data := a.readPage(r, "", "Calling stopped. New calls are refused until you turn calling back on.")
	data.Unconfirmed = idStrings(res.Unconfirmed)
	a.renderPage(w, r, data)
}

// handleResumeCalling turns calling back on.
func (a *App) handleResumeCalling(w http.ResponseWriter, r *http.Request) {
	by, ok := a.operatorIdentity(r)
	if !ok {
		a.renderState(w, r, "Your signed-in identity could not be read, so calling is still stopped.", "")
		return
	}
	if err := a.store.SetStopSwitch(r.Context(), false, by); err != nil {
		logging.Get(loggerName).Error("turn calling back on", "error", err)
		a.renderState(w, r, "Calling could not be turned back on. Nothing was changed.", "")
		return
	}
	a.renderState(w, r, "", "Calling is on again. A call can start while the daily limits allow.")
}

// renderState reads the page's state and renders it with an optional error or
// notice line.
func (a *App) renderState(w http.ResponseWriter, r *http.Request, errMsg, notice string) {
	a.renderPage(w, r, a.readPage(r, errMsg, notice))
}

// readPage reads everything the page shows. A failed read leaves the page
// saying so and calling shown as stopped, so it never reads as safe.
func (a *App) readPage(r *http.Request, errMsg, notice string) pageData {
	ctx := r.Context()
	data := pageData{
		Layout:          a.layout(r, "Test calls"),
		WordingVersions: append([]string(nil), WordingVersions...),
		StartKey:        uuid.NewString(),
		Error:           errMsg,
		Notice:          notice,
	}

	sw, err := a.store.StopSwitch(ctx)
	if err != nil {
		logging.Get(loggerName).Error("read the stop switch", "error", err)
		data.CallingStopped = true
		data.Error = joinMessages(data.Error, "Calling's state could not be read, so calling is shown as stopped.")
	} else {
		data.CallingStopped = sw.Stopped
	}

	entries, err := a.store.ListTesterEntries(ctx)
	if err != nil {
		logging.Get(loggerName).Error("list tester entries", "error", err)
		data.Error = joinMessages(data.Error, "The tester list could not be read.")
	} else {
		data.TestersCurrent, data.TestersEnded = testersSplit(entries)
	}

	calls, err := a.store.ListTestCalls(ctx)
	if err != nil {
		logging.Get(loggerName).Error("list test calls", "error", err)
		data.Error = joinMessages(data.Error, "The call list could not be read.")
	} else {
		data.Calls = callRows(calls)
	}
	return data
}

// testerEntryByID reads the entry an action names. message is set when the
// entry cannot be used, so the handler changes nothing and says why.
func (a *App) testerEntryByID(ctx context.Context, raw string) (store.TesterEntry, string) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return store.TesterEntry{}, "Choose a tester from the list."
	}
	entry, err := a.store.TesterEntryByID(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return store.TesterEntry{}, "That tester's entry no longer exists."
	case err != nil:
		logging.Get(loggerName).Error("read tester entry", "error", err)
		return store.TesterEntry{}, "The tester's entry could not be read, so nothing was changed."
	default:
		return entry, ""
	}
}

// startNotice says what became of a call the dial service accepted. A dial
// whose result is unknown reads as may still be live, never as started.
func startNotice(call store.TestCall) string {
	switch call.State {
	case store.CallStateMayStillBeLive:
		return "Twilio has not confirmed the dial, so this call may still be live. Calling does not dial it again."
	case store.CallStateEnded:
		if call.Reason != nil && *call.Reason != "" {
			return "The call ended: " + *call.Reason + "."
		}
		return "The call ended."
	default:
		return "The call has started."
	}
}

// parseAgreedAt reads when a tester agreed. The form sends local time; a time
// in the future is refused, so an entry can never end before it began.
func parseAgreedAt(raw string, now time.Time) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	var agreedAt time.Time
	var err error
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		agreedAt, err = time.ParseInLocation(layout, raw, time.Local)
		if err == nil {
			break
		}
	}
	if err != nil || agreedAt.IsZero() || agreedAt.After(now) {
		return time.Time{}, false
	}
	return agreedAt, true
}

// isWordingVersion reports whether version is one the page offers.
func isWordingVersion(version string) bool {
	for _, v := range WordingVersions {
		if v == version {
			return true
		}
	}
	return false
}

// joinMessages adds message to alert, if anything of both is set.
func joinMessages(alert, message string) string {
	switch {
	case alert == "":
		return message
	case message == "":
		return alert
	default:
		return alert + " " + message
	}
}

// idStrings formats calling's own call ids for the unconfirmed list.
func idStrings(ids []uuid.UUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	return out
}

// layout builds the chrome data for a signed-in page.
func (a *App) layout(r *http.Request, title string) LayoutData {
	user, _ := a.auth.CurrentUser(r)
	return LayoutData{Title: title, User: user}
}

// renderPage renders the page with the header and styling of the page itself.
// An htmx request gets the chrome and content Page renders, swapped into the
// existing body; any other request gets the full document around it.
func (a *App) renderPage(w http.ResponseWriter, r *http.Request, data pageData) {
	if r.Header.Get("HX-Request") != "" {
		renderFragment(w, r, Page(data))
		return
	}
	if err := renderTempl(w, r, data.Layout.Title, Page(data)); err != nil {
		http.Error(w, "The page could not be rendered.", http.StatusInternalServerError)
	}
}
