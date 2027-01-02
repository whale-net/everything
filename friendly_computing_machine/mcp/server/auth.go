package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/whale-net/everything/libs/go/whagent"
)

// unauthenticatedError is the one fixed refusal for a missing or unverifiable
// token. It wraps sdkauth.ErrInvalidToken so the SDK answers 401.
type unauthenticatedError struct{}

func (unauthenticatedError) Error() string { return "unauthenticated" }

func (unauthenticatedError) Unwrap() error { return sdkauth.ErrInvalidToken }

// Auth gates every request on a whagent-net token. The acting person comes
// only from the verified (sub_iss, sub); the agent and session ids are kept
// for logs.
type Auth struct {
	Verifier *whagent.Verifier
	Audience string
	Logger   *slog.Logger
}

// Wrap returns next behind the token check. A refused request gets HTTP 401
// with the body "unauthenticated" and one warning naming the reason.
func (a Auth) Wrap(next http.Handler) http.Handler {
	bearer := sdkauth.RequireBearerToken(a.tokenVerifier(), nil)(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bearerToken(r) == "" {
			a.Logger.WarnContext(r.Context(), "request refused", "reason", "no_bearer_token")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, unauthenticatedError{}.Error())
			return
		}
		bearer.ServeHTTP(&refusalWriter{ResponseWriter: w}, r)
	})
}

// tokenVerifier checks the token with whagent-net's verifier and stores the
// acting person for the tool call. It logs the specific reason, never the token.
func (a Auth) tokenVerifier() sdkauth.TokenVerifier {
	return func(ctx context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		claim, err := a.Verifier.Verify(ctx, token, a.Audience)
		if err != nil {
			a.Logger.WarnContext(ctx, "request refused", "reason", refusalReason(err))
			return nil, unauthenticatedError{}
		}
		return &sdkauth.TokenInfo{
			UserID:     claim.Subject,
			Expiration: claim.Expiry.Time(),
			Extra: map[string]any{personExtraKey: Person{
				SubjectIssuer: claim.SubjectIssuer,
				Subject:       claim.Subject,
				AgentID:       claim.Actor.AgentID,
				SessionID:     claim.WhagentSessionID,
			}},
		}, nil
	}
}

// bearerToken returns the token from a single "Bearer <token>" header, or ""
// when the header is missing or malformed. It matches the SDK's own parsing.
func bearerToken(r *http.Request) string {
	fields := strings.Fields(r.Header.Get("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "bearer") {
		return ""
	}
	return fields[1]
}

// refusalReason names why a token failed, for the refusal warning.
func refusalReason(err error) string {
	switch {
	case errors.Is(err, whagent.ErrInvalidSignature):
		return "invalid_signature"
	case errors.Is(err, whagent.ErrInvalidAudience):
		return "wrong_audience"
	case errors.Is(err, whagent.ErrExpired):
		return "expired"
	case errors.Is(err, whagent.ErrMissingClaim):
		return "missing_claim"
	case errors.Is(err, whagent.ErrUnknownIssuer):
		return "unknown_issuer"
	default:
		return "unverified"
	}
}

// refusalWriter replaces the SDK's 401 message with "unauthenticated" and
// drops the rest of that body. It passes everything else through, including
// flushes for streamed responses.
type refusalWriter struct {
	http.ResponseWriter
	refused bool
}

func (w *refusalWriter) WriteHeader(code int) {
	if w.refused {
		return
	}
	if code != http.StatusUnauthorized {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.refused = true
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.ResponseWriter.WriteHeader(code)
	_, _ = io.WriteString(w.ResponseWriter, unauthenticatedError{}.Error())
}

func (w *refusalWriter) Write(b []byte) (int, error) {
	if w.refused {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

func (w *refusalWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *refusalWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
