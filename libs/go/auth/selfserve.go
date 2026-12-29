package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
)

// This file is the self-serve credential API: a small REST surface a
// consuming domain mounts (via MountSelfServe, opt-in — not part of
// Provider.Mount's fixed OAuth2 endpoint set) so an already-signed-in
// caller can mint, list, and revoke their own long-lived bearer
// credentials without ever running the OAuth2 authorization-code + PKCE
// dance. This is the same CredentialStore (ProviderConfig.Credentials) and
// the same CallerResolver (ProviderConfig.Resolver) /authorize already
// uses — a self-serve mint is not a second credential lifecycle, just a
// second, script-friendly way to reach the one this package already has.
// With ProviderConfig.Binding set, listing and revoking also cover the
// caller's URL-bound credentials. Minting is unbound unless HandMadeLifetime
// makes it bound; ResourceBinding.RequireBound refuses unbound minting.
//
// Unlike /authorize, an unresolved caller here gets a plain 401, never a
// SignInURL redirect — this is a JSON API a script or fetch() call hits
// directly, not a browser navigation a human is sitting in front of.

// selfServeErrorBody is the fixed JSON error shape every self-serve
// endpoint failure renders, mirroring token.go's tokenErrorBody.
type selfServeErrorBody struct {
	Error string `json:"error"`
}

// writeSelfServeError writes a fixed JSON error body at the given status,
// with Cache-Control: no-store — like /token, a self-serve response can
// carry a bearer credential and must never be cached.
func writeSelfServeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(selfServeErrorBody{Error: code})
}

// credentialResponse is one credential as rendered to its own owner: never
// the raw token (that only ever appears once, in mintResponse, at mint
// time) and never the token_hash (NFR1 — a hash of a bearer credential is
// still a secret-shaped value with no reason to leave the database).
type credentialResponse struct {
	ID         string  `json:"id"`
	CreatedAt  string  `json:"created_at"`
	LastUsedAt *string `json:"last_used_at,omitempty"`
	RevokedAt  *string `json:"revoked_at,omitempty"`

	// Resource is the one URL a bound credential works for.
	Resource string `json:"resource,omitempty"`

	// LapsesAt is when a renewable sign-in ends unless renewed first.
	LapsesAt string `json:"lapses_at,omitempty"`

	// ExpiresAt is when a bound credential stops working. Absent means never.
	ExpiresAt *string `json:"expires_at,omitempty"`
}

// toBoundCredentialResponse renders a bound credential's metadata, including
// its URL and expiry.
func toBoundCredentialResponse(c BoundCredential) credentialResponse {
	resp := toCredentialResponse(c.Credential)
	resp.Resource = c.Resource
	if c.ExpiresAt != nil {
		s := c.ExpiresAt.Format(timeFormat)
		resp.ExpiresAt = &s
	}
	return resp
}

// mintResponse is POST /credentials' success body: the raw token, shown
// exactly once (NFR1 — Mint itself never returns it again after this),
// plus the same metadata credentialResponse otherwise renders.
type mintResponse struct {
	Token string `json:"token"`
	credentialResponse
}

func toCredentialResponse(c Credential) credentialResponse {
	resp := credentialResponse{
		ID:        c.ID.String(),
		CreatedAt: c.CreatedAt.Format(timeFormat),
	}
	if c.LastUsedAt != nil {
		s := c.LastUsedAt.Format(timeFormat)
		resp.LastUsedAt = &s
	}
	if c.RevokedAt != nil {
		s := c.RevokedAt.Format(timeFormat)
		resp.RevokedAt = &s
	}
	return resp
}

// isSignInAccessToken reports whether a bound credential is an hourly access
// token of a renewable sign-in: it came from a sign-in and expires. A
// hand-made credential expires too, but its origin is not sign-in.
func isSignInAccessToken(c BoundCredential) bool {
	return c.Origin == OriginSignIn && c.ExpiresAt != nil
}

// toSignInResponse renders a live sign-in as one row. Its ID is the sign-in's,
// which DELETE /credentials/{id} ends.
func toSignInResponse(si SignIn) credentialResponse {
	resp := credentialResponse{
		ID:        si.ID.String(),
		CreatedAt: si.CreatedAt.Format(timeFormat),
		Resource:  si.Resource,
		LapsesAt:  si.LapsesAt.Format(timeFormat),
	}
	if si.LastUsedAt != nil {
		s := si.LastUsedAt.Format(timeFormat)
		resp.LastUsedAt = &s
	}
	return resp
}

// timeFormat is RFC 3339 — the one timestamp shape every field above uses.
const timeFormat = "2006-01-02T15:04:05Z07:00"

// resolveSelfServeCaller resolves the already-authenticated caller behind
// r via ProviderConfig.Resolver, writing a 401 {"error":"unauthenticated"}
// and returning ok == false if no session is established. Every self-serve
// handler starts here.
func (p *Provider) resolveSelfServeCaller(w http.ResponseWriter, r *http.Request) (identity string, ok bool) {
	identity, resolved := p.cfg.Resolver.ResolveCaller(r)
	if !resolved {
		writeSelfServeError(w, http.StatusUnauthorized, "unauthenticated")
		return "", false
	}
	return identity, true
}

// handleMintCredential serves POST /credentials: mints a fresh long-lived
// bearer credential for the resolved caller's identity and returns it
// exactly once. There is no request body — a credential carries no label
// or scope beyond the identity it was minted for (the same identity/
// mcp_credential shape /token already produces).
func (p *Provider) handleMintCredential(w http.ResponseWriter, r *http.Request) {
	identity, ok := p.resolveSelfServeCaller(w, r)
	if !ok {
		return
	}
	if p.cfg.Binding != nil && p.cfg.Binding.HandMadeLifetime > 0 {
		p.handleMintHandMade(w, r, identity)
		return
	}

	if p.cfg.Binding.refusesUnbound() {
		writeSelfServeError(w, http.StatusBadRequest, "invalid_target")
		return
	}

	ctx := r.Context()
	if pc, ok := p.cfg.Resolver.(PersonaCaller); ok {
		persona, ok := pc.ResolveCallerPersona(r)
		if !ok {
			writeSelfServeError(w, http.StatusForbidden, "access_denied")
			return
		}
		ctx = WithPersona(ctx, persona)
	}

	rawToken, cred, err := p.cfg.Credentials.Mint(withOrigin(ctx, OriginSelfServe), identity)
	if err != nil {
		writeSelfServeError(w, http.StatusInternalServerError, "mint_failed")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(mintResponse{
		Token:              rawToken,
		credentialResponse: toCredentialResponse(cred),
	})
}

// handMadeRefusal is the 400 body for a hand-made creation that named no
// usable resource. error is the code; error_description explains it.
type handMadeRefusal struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// writeHandMadeRefusal writes a 400 handMadeRefusal. Nothing was stored.
func writeHandMadeRefusal(w http.ResponseWriter, code, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(handMadeRefusal{Error: code, ErrorDescription: description})
}

// handMadeResource returns the canonical URL the form body names, exactly
// one. The body is read only; a resource in the URL query is refused, as on
// /token. It writes the refusal and returns ok false otherwise.
func (p *Provider) handMadeResource(w http.ResponseWriter, r *http.Request) (canonical string, ok bool) {
	if p.cfg.Binding.postQueryNamesResource(r.URL.RawQuery) {
		writeHandMadeRefusal(w, "resource_in_query", "Send the resource in the form body, not the URL query.")
		return "", false
	}
	if err := r.ParseForm(); err != nil {
		writeHandMadeRefusal(w, "invalid_body", "The request body must be form-encoded.")
		return "", false
	}
	values := r.PostForm["resource"]
	switch {
	case len(values) == 0 || values[0] == "":
		writeHandMadeRefusal(w, "resource_missing", "Name the /mcp URL this credential works for: resource=<URL>.")
		return "", false
	case len(values) > 1:
		writeHandMadeRefusal(w, "resource_repeated", "Name exactly one resource, not several.")
		return "", false
	}
	kind, canonical := p.cfg.Binding.resolve(values)
	if kind != ResourceBound {
		writeHandMadeRefusal(w, "resource_not_bound", "That address is not an /mcp URL this server binds credentials to.")
		return "", false
	}
	return canonical, true
}

// handleMintHandMade is POST /credentials when ResourceBinding.HandMadeLifetime
// is set: it mints a credential bound to the one URL in the body that
// expires HandMadeLifetime from now. Every refusal happens before anything
// is stored.
func (p *Provider) handleMintHandMade(w http.ResponseWriter, r *http.Request, identity string) {
	canonical, ok := p.handMadeResource(w, r)
	if !ok {
		return
	}

	persona := ""
	if pc, isPC := p.cfg.Resolver.(PersonaCaller); isPC {
		var resolved bool
		persona, resolved = pc.ResolveCallerPersona(r)
		if !resolved {
			writeSelfServeError(w, http.StatusForbidden, "access_denied")
			return
		}
	}
	if persona == "" {
		writeSelfServeError(w, http.StatusForbidden, "access_denied")
		return
	}

	expiresAt := time.Now().Add(p.cfg.Binding.HandMadeLifetime)
	rawToken, cred, err := p.cfg.Binding.Credentials.MintHandMade(
		WithPersona(r.Context(), persona), identity, canonical, "", OriginSelfServe, expiresAt,
	)
	if err != nil {
		writeSelfServeError(w, http.StatusInternalServerError, "mint_failed")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(mintResponse{
		Token:              rawToken,
		credentialResponse: toBoundCredentialResponse(cred),
	})
}

// listCredentialsResponse is GET /credentials' success body.
type listCredentialsResponse struct {
	Credentials []credentialResponse `json:"credentials"`
}

// listedCredential is one row of GET /credentials with the time it sorts by.
type listedCredential struct {
	createdAt time.Time
	resp      credentialResponse
}

// handleListCredentials serves GET /credentials: every credential (live
// and revoked) the resolved caller has ever minted, most recent first.
// Never renders a raw token or a token_hash — once a credential is minted,
// this is the only way to see it again, and it is metadata-only. With
// ProviderConfig.Binding set it includes bound credentials. With
// ResourceBinding.SignIns set, each live sign-in is one row, and the hourly
// access tokens of sign-ins are left out.
func (p *Provider) handleListCredentials(w http.ResponseWriter, r *http.Request) {
	identity, ok := p.resolveSelfServeCaller(w, r)
	if !ok {
		return
	}

	creds, err := p.cfg.Credentials.List(r.Context(), identity)
	if err != nil {
		writeSelfServeError(w, http.StatusInternalServerError, "list_failed")
		return
	}

	rows := make([]listedCredential, 0, len(creds))
	for _, c := range creds {
		rows = append(rows, listedCredential{createdAt: c.CreatedAt, resp: toCredentialResponse(c)})
	}
	if binding := p.cfg.Binding; binding != nil {
		bound, err := binding.Credentials.List(r.Context(), identity)
		if err != nil {
			writeSelfServeError(w, http.StatusInternalServerError, "list_failed")
			return
		}
		for _, c := range bound {
			if binding.SignIns != nil && isSignInAccessToken(c) {
				continue
			}
			rows = append(rows, listedCredential{createdAt: c.CreatedAt, resp: toBoundCredentialResponse(c)})
		}
		if binding.SignIns != nil {
			signIns, err := binding.SignIns.List(r.Context(), identity)
			if err != nil {
				writeSelfServeError(w, http.StatusInternalServerError, "list_failed")
				return
			}
			for _, si := range signIns {
				rows = append(rows, listedCredential{createdAt: si.CreatedAt, resp: toSignInResponse(si)})
			}
		}
		slices.SortStableFunc(rows, func(a, b listedCredential) int { return b.createdAt.Compare(a.createdAt) })
	}

	resp := listCredentialsResponse{Credentials: []credentialResponse{}}
	for _, row := range rows {
		resp.Credentials = append(resp.Credentials, row.resp)
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}

// handleRevokeCredential serves DELETE /credentials/{id}: revokes the
// credential if it is live and owned by the resolved caller. Idempotent
// (CredentialStore.Revoke's own contract) — revoking an already-revoked,
// nonexistent, or not-owned id still reports success (204) rather than
// leaking which case occurred.
func (p *Provider) handleRevokeCredential(w http.ResponseWriter, r *http.Request) {
	identity, ok := p.resolveSelfServeCaller(w, r)
	if !ok {
		return
	}

	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeSelfServeError(w, http.StatusBadRequest, "invalid_id")
		return
	}

	if err := p.cfg.Credentials.Revoke(r.Context(), id, identity); err != nil {
		writeSelfServeError(w, http.StatusInternalServerError, "revoke_failed")
		return
	}
	// The id is in at most one store; revoking in the other is a no-op.
	if binding := p.cfg.Binding; binding != nil {
		if err := binding.Credentials.Revoke(r.Context(), id, identity); err != nil {
			writeSelfServeError(w, http.StatusInternalServerError, "revoke_failed")
			return
		}
		if binding.SignIns != nil {
			if err := binding.SignIns.Revoke(r.Context(), id, identity); err != nil {
				writeSelfServeError(w, http.StatusInternalServerError, "revoke_failed")
				return
			}
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

// selfServeCredentialsPath and selfServeCredentialPath are the fixed paths
// MountSelfServe registers. Not configurable, for the same reason
// provider.go's OAuth2 paths aren't: a fixed, predictable surface beats a
// per-deployment path a client would have to be told about separately.
const (
	selfServeCredentialsPath = "/credentials"
	selfServeCredentialPath  = "/credentials/{id}"
)

// ErrSelfServeRequiresResolver is returned by MountSelfServe when
// ProviderConfig.Resolver is nil. NewProvider already requires Resolver to
// be non-nil, so this only fires if a caller somehow got past that (kept
// as a defensive, named error rather than a panic).
var ErrSelfServeRequiresResolver = errors.New("auth: MountSelfServe requires a non-nil ProviderConfig.Resolver")

// MountSelfServe registers the self-serve credential API on mux: POST
// /credentials (mint), GET /credentials (list), and DELETE /credentials/
// {id} (revoke) — all authenticated the same way /authorize is, via
// ProviderConfig.Resolver reading whatever session the consuming domain's
// own sign-in flow already established.
//
// This is deliberately opt-in and separate from Provider.Mount: a domain
// that only wants the OAuth2 authorization-code + PKCE flow (the shape
// every MCP client already speaks) is not forced to also expose a
// script-friendly PAT-minting API just by calling Mount. A domain that
// wants both (e.g. so a human can mint a static token for a non-OAuth2
// harness once, from a browser, instead of running that harness through
// the OAuth2 dance every time) calls both Mount and MountSelfServe on the
// same mux.
func (p *Provider) MountSelfServe(mux *http.ServeMux) error {
	if p.cfg.Resolver == nil {
		return ErrSelfServeRequiresResolver
	}
	mux.HandleFunc("POST "+selfServeCredentialsPath, p.handleMintCredential)
	mux.HandleFunc("GET "+selfServeCredentialsPath, p.handleListCredentials)
	mux.HandleFunc("DELETE "+selfServeCredentialPath, p.handleRevokeCredential)
	return nil
}
