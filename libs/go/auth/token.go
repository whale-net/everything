package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// tokenErrorBody is the RFC 6749 §5.2 JSON error body every /token failure
// mode renders. error_description is intentionally omitted everywhere in
// this file — every failure (expired code, mismatched client_id/
// redirect_uri, wrong code_verifier, unknown/already-consumed code) must
// produce a byte-identical invalid_grant response (#1642), and the surest
// way to guarantee that is to never populate a field that could vary
// between call sites.
type tokenErrorBody struct {
	Error string `json:"error"`
}

// writeTokenError writes a fixed RFC 6749 §5.2 error body at the given
// status, with Cache-Control: no-store — a /token response, success or
// failure, must never be cached (it can carry a bearer credential).
func writeTokenError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(tokenErrorBody{Error: code})
}

// writeInvalidGrant is the single call site every /token failure mode that
// must be indistinguishable from every other routes through: expired code,
// mismatched client_id, mismatched redirect_uri, wrong code_verifier, and
// unknown/already-consumed code all render this exact body (#1642) so a
// client (or an attacker probing the endpoint) cannot learn which check
// failed.
func writeInvalidGrant(w http.ResponseWriter) {
	writeTokenError(w, http.StatusBadRequest, "invalid_grant")
}

// tokenResponse is the success body. An unbound sign-in, and every sign-in
// when ResourceBinding.SignIns is nil, gets access_token and token_type only.
// A renewable sign-in also gets expires_in and refresh_token, which
// omitempty keeps out of every other body.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

// handleToken serves the OAuth2 POST /token endpoint. grant_type
// authorization_code atomically consumes the single-use authorization code,
// verifies it against code_verifier (verifyCodeChallenge, pkce.go) plus
// client_id/redirect_uri/expiry, and mints a bearer credential:
// ProviderConfig.Credentials.Mint for an unbound code, or, for a bound one,
// a renewable sign-in (ResourceBinding.SignIns) or a plain bound credential.
// With ResourceBinding.SignIns set, grant_type refresh_token renews a
// sign-in (handleRefresh). Any other grant_type, including client_credentials,
// is unsupported_grant_type.
//
// An exchange naming any other resource, or any resource in the URL query, is
// refused with invalid_target. Never logs the raw code, code_verifier, or
// any token (NFR1); nothing in this function or its callees logs at all.
func (p *Provider) handleToken(w http.ResponseWriter, r *http.Request) {
	contentType := r.Header.Get("Content-Type")
	if !strings.HasPrefix(contentType, "application/x-www-form-urlencoded") {
		writeTokenError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	// ParseForm also fails on a bad query. With Binding set that is refused
	// below, once the code has been used up.
	refuseTarget := p.cfg.Binding.postQueryNamesResource(r.URL.RawQuery)
	if err := r.ParseForm(); err != nil && !refuseTarget {
		writeTokenError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	// grant_type is checked before any other field: an unsupported
	// grant_type is rejected on its own terms, regardless of whether the
	// request also happens to carry an authorization_code-shaped payload
	// (#1642 — device-code and client-credentials are explicitly out of
	// scope and must not be reachable at all).
	switch grantType := r.PostForm.Get("grant_type"); {
	case grantType == "authorization_code":
	case grantType == "refresh_token" && p.renewable():
		p.handleRefresh(w, r, refuseTarget)
		return
	default:
		writeTokenError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}

	code := r.PostForm.Get("code")
	codeVerifier := r.PostForm.Get("code_verifier")
	clientID := r.PostForm.Get("client_id")
	redirectURI := r.PostForm.Get("redirect_uri")
	if code == "" || codeVerifier == "" || clientID == "" || redirectURI == "" {
		writeTokenError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	// Consume is atomic and single-use: a second exchange of the same code
	// — concurrent or sequential — always misses here, whether the store is
	// the in-process map (memoryAuthCodeStore) or Postgres (pgxAuthCodeStore,
	// whose DELETE ... RETURNING makes this Postgres's own atomicity
	// guarantee, not an in-process lock).
	authCode, err := p.consumeCode(r.Context(), code)
	if err != nil {
		// Unknown, never-issued, and already-consumed codes all land here
		// and all render the same invalid_grant body as every other
		// failure mode below.
		writeInvalidGrant(w)
		return
	}

	if time.Now().After(authCode.ExpiresAt) {
		writeInvalidGrant(w)
		return
	}
	if authCode.ClientID != clientID {
		writeInvalidGrant(w)
		return
	}
	if authCode.RedirectURI != redirectURI {
		writeInvalidGrant(w)
		return
	}
	if !verifyCodeChallenge(codeVerifier, authCode.CodeChallenge) {
		writeInvalidGrant(w)
		return
	}

	// Checked last, so a bad code gets invalid_grant whatever resource is named.
	if p.cfg.Binding != nil && (refuseTarget || !p.cfg.Binding.allowsExchange(authCode.Resource, r.PostForm["resource"])) {
		writeTokenError(w, http.StatusBadRequest, "invalid_target")
		return
	}

	ctx := withOrigin(WithPersona(r.Context(), authCode.Persona), OriginSignIn)
	if authCode.Resource != "" && p.renewable() {
		tokens, err := p.cfg.Binding.SignIns.Start(ctx, authCode.Identity, authCode.Resource, authCode.ClientID)
		if err != nil {
			writeTokenError(w, http.StatusInternalServerError, "server_error")
			return
		}
		writeSignInTokens(w, tokens)
		return
	}
	var rawToken string
	if authCode.Resource != "" {
		rawToken, _, err = p.cfg.Binding.Credentials.MintBound(ctx, authCode.Identity, authCode.Resource)
	} else {
		rawToken, _, err = p.cfg.Credentials.Mint(ctx, authCode.Identity)
	}
	if err != nil {
		writeTokenError(w, http.StatusInternalServerError, "server_error")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(tokenResponse{
		AccessToken: rawToken,
		TokenType:   "Bearer",
	})
}

// renewable reports whether sign-ins are renewable: ResourceBinding.SignIns is
// set. Without it, the token endpoint has no refresh_token grant.
func (p *Provider) renewable() bool {
	return p.cfg.Binding != nil && p.cfg.Binding.SignIns != nil
}

// handleRefresh serves grant_type=refresh_token. The renewal token and client_id
// are required, and the resource is read from the body only: a URL-query
// resource, or more than one, is invalid_target. A resource naming another URL
// is invalid_target and leaves the renewal token as it was. A store failure is
// a 5xx, never invalid_grant, which a client treats as the end of its sign-in.
func (p *Provider) handleRefresh(w http.ResponseWriter, r *http.Request, refuseTarget bool) {
	renewalToken := r.PostForm.Get("refresh_token")
	clientID := r.PostForm.Get("client_id")
	if renewalToken == "" || clientID == "" {
		writeTokenError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	values := r.PostForm["resource"]
	resource := ""
	switch {
	case refuseTarget || len(values) > 1:
		writeTokenError(w, http.StatusBadRequest, "invalid_target")
		return
	case len(values) == 1 && values[0] != "":
		kind, canonical := p.cfg.Binding.resolve(values)
		if kind != ResourceBound {
			writeTokenError(w, http.StatusBadRequest, "invalid_target")
			return
		}
		resource = canonical
	}

	tokens, err := p.cfg.Binding.SignIns.Renew(r.Context(), renewalToken, clientID, resource)
	switch {
	case errors.Is(err, ErrInvalidRenewal):
		writeInvalidGrant(w)
		return
	case errors.Is(err, ErrRenewalTarget):
		writeTokenError(w, http.StatusBadRequest, "invalid_target")
		return
	case err != nil:
		writeTokenError(w, http.StatusInternalServerError, "server_error")
		return
	}
	writeSignInTokens(w, tokens)
}

// writeSignInTokens writes a renewable sign-in's access and renewal tokens. Both
// are raw and returned once, so the response is never cached.
func writeSignInTokens(w http.ResponseWriter, tokens SignInTokens) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(tokenResponse{
		AccessToken:  tokens.AccessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int64(tokens.AccessTokenLifetime / time.Second),
		RefreshToken: tokens.RenewalToken,
	})
}

// consumeCode redeems rawCode from whichever store holds it. Resource is empty
// for an unbound code. The unbound store goes first so that unbound sign-ins
// never depend on the bound one.
func (p *Provider) consumeCode(ctx context.Context, rawCode string) (BoundAuthCode, error) {
	code, err := p.cfg.AuthCodes.Consume(ctx, rawCode)
	if err == nil {
		return BoundAuthCode{AuthCode: code}, nil
	}
	if p.cfg.Binding == nil {
		return BoundAuthCode{}, err
	}
	return p.cfg.Binding.AuthCodes.Consume(ctx, rawCode)
}
