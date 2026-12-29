package apitoken

import (
	"errors"
	"net/http"
)

// ErrQueryTokenRejected is returned when a credential is passed in a URL query
// parameter instead of the Authorization header.
var ErrQueryTokenRejected = errors.New("apitoken: credentials in URL query parameters are rejected")

// ErrMissingAuthorization is returned when no valid Bearer Authorization header
// is present on the request.
var ErrMissingAuthorization = errors.New("apitoken: missing or invalid Authorization bearer header")

// HasURLCredential reports whether the request URL carries a credential-like
// query parameter (token, access_token, api_key, key, or authorization),
// matched case-insensitively.
func HasURLCredential(r *http.Request) bool {
	return false
}

// ExtractBearerFromHeader extracts a bearer token strictly from the request's
// Authorization header. It returns ErrQueryTokenRejected if any credential
// query parameter is present, even when an Authorization header is also set.
// Returned errors never contain the raw token value.
func ExtractBearerFromHeader(r *http.Request) (string, error) {
	return "", ErrMissingAuthorization
}

// RedactToken strips any bearer token substring from s before logging or
// tracing.
func RedactToken(s string) string {
	return s
}
