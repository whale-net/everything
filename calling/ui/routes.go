package ui

import "net/http"

// Route is one page or action on the operator page.
type Route struct {
	Method string
	Path   string
	handle func(a *App, w http.ResponseWriter, r *http.Request)
}

// Pattern is the net/http ServeMux pattern for the route.
func (rt Route) Pattern() string {
	return rt.Method + " " + rt.Path
}

// routeTable is the single list of every operator-page route. Register mounts
// exactly this list and tests enumerate it, so a new route cannot be missed.
var routeTable = []Route{
	{http.MethodGet, "/{$}", (*App).handlePage},
	{http.MethodPost, "/testers", (*App).handleAddTester},
	{http.MethodPost, "/testers/{id}/end", (*App).handleEndTester},
	{http.MethodPost, "/calls/start", (*App).handleStartCall},
	{http.MethodPost, "/calling/stop-all", (*App).handleStopAll},
	{http.MethodPost, "/calling/resume", (*App).handleResumeCalling},
}

// Routes returns every operator-page route. Every one of them requires the
// operator role; /auth/* is sign-in plumbing and /health is the server's.
func Routes() []Route {
	return append([]Route(nil), routeTable...)
}

// Register mounts the operator page, its actions and the sign-in plumbing on
// mux. Every route in routeTable is wrapped with the operator check.
func (a *App) Register(mux *http.ServeMux) {
	mux.HandleFunc("/auth/login", a.auth.HandleLogin)
	mux.HandleFunc("/auth/callback", a.auth.HandleCallback)
	mux.HandleFunc("/auth/logout", a.auth.HandleLogout)
	for _, rt := range routeTable {
		route := rt
		mux.HandleFunc(route.Pattern(), a.operatorOnly(func(w http.ResponseWriter, r *http.Request) {
			route.handle(a, w, r)
		}))
	}
}
