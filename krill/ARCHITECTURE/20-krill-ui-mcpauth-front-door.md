# krill/ui and the auth front door (the auth-flow gap)

Landing the migration above was necessary but not sufficient: `mcp`'s
auth door verifies credentials, but nothing in M1 ever *minted* one.
`krill/mcp/main.go` constructs no `auth.Provider` — only
`auth.NewCredentialStore` (verification) — so there was no
`/authorize`, `/token`, `/register`, or discovery metadata anywhere in
krill, and every other domain's own front door (`audience_score_system`,
`whagent_net`) solves this by setting `auth.ProviderConfig.SignInURL`
to its own web UI's `/login` route (`libs/go/auth/authorize.go`:
`/authorize` 401s outright when `SignInURL` is unset and the caller isn't
already resolved). krill had no UI to point at — `PRODUCT.md`'s roadmap
defers a real web UI to "Later" (C19).

`krill/ui` (`krill/ui/main.go`) is the minimum viable fix: a standalone
binary that does nothing but (1) Keycloak sign-in via `//libs/go/htmxauth`
(migration `007_ui_sessions`) and (2) construct and mount an
`auth.Provider` (migration `006_mcpauth_credential`, shared with `mcp`)
with `SignInURL: "/login"`.

> `mcp` has since stopped reading `mcp_credential`: it accepts only the
> URL-bound tokens described at the end of this file.
>
> `krill/ui` has since grown well past that minimum. The persistent nav
> shell and its four areas — ops console, design-session browser,
> spec+delivery browser, credential widget — now live behind the sign-in,
> rendered with `templ` on the shared `//libs/go/htmxui` + daisyUI stack
> (`krill/ui/README.md`). The OAuth2 path described below is unchanged and
> must stay completable regardless of what the shell behind it grows.

`krill/ui/auth.go`'s `mcpCallerResolver`
reads the signed-in operator's session and encodes their `(iss, sub)` pair
via the new `//krill/identity` package (mirroring
`whagent_net/mcpidentity`'s encoding exactly) — krill has no person/user
table to key an identity to instead (NFR1). This completes the
authorization-code + PKCE round trip end to end (discovery → registration
→ sign-in → `/authorize` → consent page → `/token` → a credential `mcp`'s
`NewCredentialStore` can verify), but deliberately does **not** touch
persona resolution: `krill/mcp/server/auth.go`'s `PersonaMiddleware` still
resolves every auth-authenticated caller to `PersonaSwarmOperator`
unconditionally, exactly as before. Widening that resolution to a real
identity → persona lookup is C12's own job (`PRODUCT.md`'s M2), not this
gap-fix's — see `auth.go`'s doc comment.

## URL-bound tokens have their own tables

Migration `040_mcp_bound_credential` adds `mcp_bound_credential` and
`mcp_bound_auth_code` for tokens and sign-in codes that work for one URL only,
through `//libs/go/auth`'s `BoundCredentialStore` and `BoundAuthCodeStore`. `mcp`
verifies bound tokens at `/mcp` (see
[`38-filtered-mcp-endpoint.md`](38-filtered-mcp-endpoint.md)). `krill/ui` issues
them from the Credentials page and from sign-in to a `/mcp` URL.

- **Why not a column on `mcp_credential`:** a server without the binding check
  looks only at the token hash and `revoked_at`. During a rollout or after a
  rollback it would ignore the column and accept the token everywhere. It never
  queries the new table, so it refuses the token instead.
- **Why codes too:** a `krill/ui` replica without the binding check would redeem
  a bound code from `mcp_auth_code` for an unbound token.
- **Rule:** never write a bound token to `mcp_credential` or a bound code to
  `mcp_auth_code`. The down migration drops the bound tables without copying
  their rows: rolling back may end a bound token, never unbind it.

Migration `mcp_sign_in` adds `mcp_sign_in` and `mcp_renewal_token` for
sign-ins that renew their access tokens. `krill/ui` writes and renews them
through `auth.SignInStore`. Access tokens stay in `mcp_bound_credential`, where a deployed `mcp` already honours
expiry and revocation. A renewal token must never be written there or to
`mcp_credential`, where it would work as a bearer token.

Migration 040 also adds a nullable `mcp_credential.origin`, in which `krill/ui`
records how a credential was created; NULL means unknown. `krill/ui` also lists
and revokes bound credentials on its credentials page (`krill/ui/README.md`).

## URL-bound sign-in

`krill/ui/auth.go` sets `auth.ProviderConfig.Binding` (`mcpURLBinding`). The
requested `resource` decides the token:

- **Empty, the base address, or an original mount** (`/mcp/spec` etc.):
  `invalid_target`, and nothing is issued. `RequireBound` closes the unbound
  path, and the original mounts no longer exist.
- **A valid `/mcp` URL** (`krill/mcpurl`): a token in `mcp_bound_credential`
  bound to the canonical URL, with the code in `mcp_bound_auth_code`. Its
  canonical form is the one `mcp` checks.
- **Anything else, or an invalid filter:** `invalid_target`, and nothing is
  issued.

The binding's stores open lazily, as the credentials page's stores do. While
the tables are missing, a bound sign-in fails at `Save` or
`MintBound` with a server error, and the boot logs one WARNING. It never falls
back to an unbound token. A bound sign-in issues an expiring access token and a
renewal token; see "Sign-in renewal" below.

**Rollback.** Rolling back changes only what is issued:

- An older `api` or `mcp` cannot accept a bound token, since it reads only
  `mcp_credential`. No revocation is needed before a rollback.
- A `krill-ui` rolled back to before this change issues no bound tokens. Its
  provider has no `Binding`, so it refuses a bound code from `mcp_bound_auth_code`.
- A `krill-ui` rolled back to before the Credentials page change cannot list or
  revoke bound tokens, so revoke them again after rolling forward.

## Sign-in renewal

A bound sign-in (`mcpURLBinding`'s `SignIns`, `libs/go/auth/signin.go`) issues
two tokens. The sign-in row is in `mcp_sign_in`. The access token is a row in
`mcp_bound_credential` with its `sign_in_id` and `expires_at`, which `mcp`
checks. The renewal token is stored only as a hash in `mcp_renewal_token`, so
it is never accepted as a bearer token.

- **Access token:** works for one hour (`AccessTokenLifetime`). The token
  response states it as `expires_in: 3600`. `mcp` refuses it at `/mcp` once
  `expires_at` has passed.
- **Renewal:** `POST /token` with `grant_type=refresh_token`, `refresh_token`,
  `client_id` and, optionally, `resource`. Only the client that started the
  sign-in may renew it; any other gets `invalid_grant`. A `resource` naming
  another URL gets `invalid_target` and issues nothing. A renewal issues a new
  access token and renewal token with the same identity, persona and URL, and
  it calls no Keycloak. It also restarts the 30-day lapse.
- **Lapse:** a sign-in not renewed for 30 days refuses renewal with
  `invalid_grant`, and the user signs in again. A lapse is not recorded as an
  end, and the Credentials page stops listing the sign-in.
- **Replaced renewal token:** each renewal replaces the renewal token. For 60
  seconds after the replacement, the old token still renews, so two processes
  of one client that renew at the same moment both get working tokens. After
  60 seconds, presenting the old token:
  - ends the sign-in (`end_reason = 'reused'`, every access token refused) if
    any token issued since the replacement has been used;
  - otherwise, as when the client never received the answer, refuses the
    unused access tokens, counts them as replaced, and issues a new pair. The
    sign-in stays live.
- **Accepted risk:** a stolen replaced renewal token works until a replacement
  is used. While nothing issued since the replacement has been used, presenting
  the stolen token issues a new pair. The rule accepts this so that a lost
  answer does not sign the user out.
- **Revoke:** ending a sign-in on the Credentials page refuses its access token
  and renewal token at once, before the access token's hour has passed.
- **Time limit:** each sign-in or renewal runs in one transaction bounded to 5
  seconds (`signInTimeout`), including waits for a connection and for locks. On
  timeout nothing is kept, the client gets `server_error`, and its renewal
  token is unchanged, so it can retry.

**Rollback of renewal.** `mcp` needs no change, since it already honours expiry
and revocation. A `krill-ui` rolled back to before this change cannot renew,
issues tokens without an expiry, and its Revoke ends one access token but not
the sign-in. Revoke again after rolling forward.

**Release order for `/mcp` refusing bound tokens with no expiry.** `mcp` sets
`RequireExpiry`, so a URL-bound token with no `expires_at` gets 401. Roll out
the UI first: every `krill-ui` replica must issue expiries before `mcp` refuses
their absence.

- **Rolling back the UI** to before this change: roll `mcp` back to before
  this change first, or new sign-ins get 401. An older `mcp` accepts tokens
  without an expiry again, but still refuses expired and revoked ones.
- **Tokens issued before the expiry requirement** (no `expires_at`) stop
  working at `/mcp`. Their holders sign in once more.
