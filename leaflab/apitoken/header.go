package apitoken

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
)

// ErrQueryTokenRejected is returned when a credential is passed in a URL query
// parameter instead of the Authorization header.
var ErrQueryTokenRejected = errors.New("apitoken: credentials in URL query parameters are rejected")

// ErrMissingAuthorization is returned when no valid Bearer Authorization header
// is present on the request.
var ErrMissingAuthorization = errors.New("apitoken: missing or invalid Authorization bearer header")

var credentialQueryParams = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"api_key":       {},
	"key":           {},
	"authorization": {},
}

var bearerTokenPattern = regexp.MustCompile(`(?i)(bearer\s+)(\S+)`)

// HasURLCredential reports whether the request URL carries a credential-like
// query parameter (token, access_token, api_key, key, or authorization),
// matched case-insensitively.
func HasURLCredential(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	for name := range r.URL.Query() {
		if _, ok := credentialQueryParams[strings.ToLower(name)]; ok {
			return true
		}
	}
	return false
}

// ExtractBearerFromHeader extracts a bearer token strictly from the request's
// Authorization header. It returns ErrQueryTokenRejected if any credential
// query parameter is present, even when an Authorization header is also set.
// Returned errors never contain the raw token value.
func ExtractBearerFromHeader(r *http.Request) (string, error) {
	if r == nil {
		return "", ErrMissingAuthorization
	}
	if HasURLCredential(r) {
		return "", ErrQueryTokenRejected
	}
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", ErrMissingAuthorization
	}
	raw := strings.TrimSpace(values[0])
	scheme, token, ok := strings.Cut(raw, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", ErrMissingAuthorization
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", ErrMissingAuthorization
	}
	return token, nil
}

// RedactToken strips any bearer token substring from s before logging or
// tracing.
func RedactToken(s string) string {
	return bearerTokenPattern.ReplaceAllString(s, "${1}[REDACTED]")
}
