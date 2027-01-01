// Package voiceassets embeds the ES modules the session page uses to keep
// speech audio in the operator's browser (recordings now, generated reply
// speech later) and serves them under /static/voice/.
//
// Audio itself never reaches this package: the modules store it in
// IndexedDB, expire it after 24 hours, and clear it on sign-out.
package voiceassets

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
)

//go:embed *.js
var modules embed.FS

const contentTypeJS = "text/javascript; charset=utf-8"

// Handler serves the embedded voice modules by name (for example
// "audio_store.js"). Mount it at GET /static/voice/ with
// http.StripPrefix("/static/voice/", voiceassets.Handler()).
//
// Responses carry a content-derived ETag and Cache-Control: no-cache, so
// the browser revalidates each module and a deploy that changes one cannot
// leave a stale script in place.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" || strings.Contains(name, "/") || !strings.HasSuffix(name, ".js") {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}

		data, err := modules.ReadFile(name)
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}

		sum := sha256.Sum256(data)
		etag := `"` + hex.EncodeToString(sum[:8]) + `"`

		h := w.Header()
		h.Set("Content-Type", contentTypeJS)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("ETag", etag)
		h.Set("Cache-Control", "no-cache")
		if match := r.Header.Get("If-None-Match"); match != "" && (match == etag || match == "*") {
			w.WriteHeader(http.StatusNotModified)
			return
		}

		h.Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(data)
	})
}
