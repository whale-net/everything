package ui

import (
	"net/http"
)

// handlePage renders the operator page: the tester list, the start-a-call
// form, the stop-all action and the call list.
func (a *App) handlePage(w http.ResponseWriter, r *http.Request) {
	a.renderPage(w, r, pageData{Layout: a.layout(r, "Test calls")})
}

// handleAddTester adds one tester entry for the signed-in operator.
func (a *App) handleAddTester(w http.ResponseWriter, r *http.Request) {
	notImplemented(w)
}

// handleEndTester ends one tester entry through calling/callend.
func (a *App) handleEndTester(w http.ResponseWriter, r *http.Request) {
	notImplemented(w)
}

// handleStartCall starts one test call through calling/dial with the form's
// key.
func (a *App) handleStartCall(w http.ResponseWriter, r *http.Request) {
	notImplemented(w)
}

// handleStopAll stops all calling through calling/callend and lists the calls
// that could not be confirmed as ended.
func (a *App) handleStopAll(w http.ResponseWriter, r *http.Request) {
	notImplemented(w)
}

// handleResumeCalling turns calling back on.
func (a *App) handleResumeCalling(w http.ResponseWriter, r *http.Request) {
	notImplemented(w)
}

// layout builds the chrome data for a signed-in page.
func (a *App) layout(r *http.Request, title string) LayoutData {
	user, _ := a.auth.CurrentUser(r)
	return LayoutData{Title: title, User: user}
}

func (a *App) renderPage(w http.ResponseWriter, r *http.Request, data pageData) {
	if err := renderTempl(w, r, data.Layout.Title, Page(data)); err != nil {
		http.Error(w, "The page could not be rendered.", http.StatusInternalServerError)
	}
}

func notImplemented(w http.ResponseWriter) {
	http.Error(w, "This action is not implemented yet.", http.StatusNotImplemented)
}
