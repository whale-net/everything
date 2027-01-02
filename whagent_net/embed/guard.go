package embed

import (
	"net/http"
	"strings"
)

// SameOrigin refuses a request not made from this page's own origin. Wrap
// every state-changing route in it so a refused request reaches no hook and
// no whagent call. SameSite cookies are not enough: a sibling subdomain is
// same-site but not same-origin.
//
// The expected origin is built from the request's scheme and Host; a
// TLS-terminating proxy must forward both as described on requestOrigin.
func SameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin needs every Sec-Fetch-Site to be same-origin and exactly one
// Origin matching requestOrigin. A request with no Origin is refused.
func sameOrigin(r *http.Request) bool {
	for _, site := range r.Header.Values("Sec-Fetch-Site") {
		if site != "same-origin" {
			return false
		}
	}
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && strings.EqualFold(origins[0], requestOrigin(r))
}

// requestOrigin is the scheme and host the browser used for this page.
//
// Behind a TLS-terminating proxy, the proxy must pass the browser's Host
// header through unchanged (for nginx, proxy_set_header Host $host), so r.Host
// is the public host. It must also set X-Forwarded-Proto to the browser-facing
// scheme, replacing any client-sent value rather than appending to it.
//
// X-Forwarded-Proto is trusted without a proxy allow-list. It can only make
// the guard refuse: Origin is set by the browser, and a cross-origin page
// cannot send X-Forwarded-Proto without a CORS preflight this server never
// answers. A misconfigured proxy therefore fails closed with 403, never open.
func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
