package main

import (
	"net/http"
	"os"

	"github.com/whale-net/everything/calling/ui"
)

// newMux serves the health endpoint, which is exempt from the operator
// sign-in check, and mounts the operator page routes when app is set.
func newMux(app *ui.App) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	if app != nil {
		app.Register(mux)
	}
	return mux
}

// getEnv returns the environment value for key, or def when it is unset or empty.
func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
