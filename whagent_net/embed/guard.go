package embed

import "net/http"

// SameOrigin refuses a request not made from this page's own origin. Wrap
// every state-changing route in it so a refused request reaches no hook and
// no whagent call. SameSite cookies are not enough: a sibling subdomain is
// same-site but not same-origin.
func SameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin needs Origin to match this request's scheme and host exactly,
// and any Sec-Fetch-Site to be same-origin.
func sameOrigin(r *http.Request) bool {
	for _, site := range r.Header.Values("Sec-Fetch-Site") {
		if site != "same-origin" {
			return false
		}
	}
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && origins[0] == requestOrigin(r)
}

// requestOrigin is the scheme and host the browser saw. A TLS-terminating
// proxy must forward X-Forwarded-Proto for the scheme to match.
func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
