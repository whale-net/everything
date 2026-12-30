# auth — MCP OAuth2 authorization-server front end + credential lifecycle store

A Go library providing an OAuth2 authorization-server front end for MCP
(Model Context Protocol) servers — RFC 9728/8414 discovery metadata, RFC
7591 dynamic client registration (this doc), and (via #1642)
authorization-code + PKCE `/authorize`/`/token` endpoints — together with
the credential lifecycle (mint / verify / revoke / list) for the opaque
bearer credential that front end issues.

## What this is (and isn't)

This package runs its own OAuth2 authorization server; it does not, however,
verify a caller's identity against an *external* identity provider
(Keycloak, Google OIDC, or any other obtain-step IdP) itself. By the time
its `/authorize` endpoint runs, the consuming domain's own sign-in flow has
already established who the caller is (a session cookie, a trusted proxy
header, ...); `CallerResolver` (see `resolver.go`) just reads that
already-established identity back off the request. The credential this
library then mints is a long-lived, database-backed, individually
revocable bearer token an MCP client presents on every subsequent call.
See `auth.go`'s package doc for the full "what this is not" boundary
(no external-IdP verification, no refresh lifecycle for hand-made
credentials). A second, opt-in store holds credentials that work for one URL
only: see "URL-bound credentials and codes". Its opt-in renewable sign-ins,
with one-hour access tokens and a refresh_token grant, are in "Turning
renewal on".

This package has **zero domain-specific types or imports** (NFR2) —
`Identity` is a plain `string`. The worked precedent this behavior was
lifted from is `audience_score_system/store/credential.go`
(`CredentialStore` over `mcp_credential`, migration 005); read that file for
the exact behavioral bar this package reproduces.

## Schema ownership — the consuming domain owns the migration

This library does **not** own, embed, or run any migration. Exactly like
`libs/go/htmxauth`'s `DBSessionManager` (see its `README.md` "DB-Backed
Sessions" section and `db_session.go`'s `probeSessionTable`), it:

- names an **unqualified** table (`StoreConfig.TableName`, default
  `mcp_credential`) so every query — including the boot-time preflight
  probe — resolves through the same `search_path` the runtime uses;
- probes that table at construction time and fails loudly, naming the
  table, if it is missing;
- expects the consuming domain's own migration tooling to have created the
  table before the first call to `NewCredentialStore`.

### Schema contract

A consuming migration must create exactly this shape. The identity column's
name and type are configurable (`StoreConfig.IdentityColumn`,
`StoreConfig.IdentityCast`); everything else must match.

```sql
-- Generic consumer (identity is an opaque string, e.g. a service-account name):
CREATE TABLE mcp_credential (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    identity     TEXT        NOT NULL,
    token_hash   TEXT        NOT NULL UNIQUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);
CREATE INDEX mcp_credential_token_hash ON mcp_credential(token_hash) WHERE revoked_at IS NULL;
CREATE INDEX mcp_credential_identity ON mcp_credential(identity);
```

```sql
-- ASS-shaped consumer (identity is a Person UUID foreign key):
CREATE TABLE mcp_credential (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    person_id    UUID        NOT NULL REFERENCES person(id),
    token_hash   TEXT        NOT NULL UNIQUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);
CREATE INDEX mcp_credential_token_hash ON mcp_credential(token_hash) WHERE revoked_at IS NULL;
CREATE INDEX mcp_credential_person_id ON mcp_credential(person_id);
```

The ASS consumer sets `StoreConfig{TableName: "mcp_credential", IdentityColumn: "person_id"}`.

**Optional `name` column.** A consumer whose table also carries an
operator-chosen credential name adds

```sql
ALTER TABLE mcp_credential ADD COLUMN name TEXT;
CREATE UNIQUE INDEX mcp_credential_identity_name_live
    ON mcp_credential(identity, name)
    WHERE revoked_at IS NULL AND name IS NOT NULL;
```

and sets `StoreConfig.NameColumn: "name"`. The index's partial predicate is
what makes revoking free the name for reuse; `name IS NOT NULL` keeps
unnamed rows — every credential minted by `Mint` — out of the constraint
entirely, so they never collide with each other.

Leaving `NameColumn` unset (the default, and what every other domain does)
leaves every generated SQL string byte-for-byte unchanged, so a table with
no name column needs no migration at all. Only then does the store satisfy
`NamedCredentialStore`, whose extra `MintNamed(ctx, identity, name)` refuses
an empty name (`ErrCredentialNameRequired`) and a name already live on
another of that identity's credentials (`ErrCredentialNameTaken`) — the two
refusals a UI has to tell apart. `Mint` itself is unchanged on a
name-configured store: it writes NULL.

**Optional `origin` column.** A consumer that wants to show how each
credential was created adds

```sql
ALTER TABLE mcp_credential ADD COLUMN origin TEXT;
```

and sets `StoreConfig.OriginColumn: "origin"`. The store then writes
`sign_in` (`POST /token`), `self_serve` (`POST /credentials`) or `named`
(`MintNamed`) and reads it back as `Credential.Origin`. It writes NULL when
`Mint` is called directly, so keep the column nullable with no default. NULL
means "unknown", which also covers rows from before the column and rows
written by a server that does not set `OriginColumn`. Unset, all generated SQL
is unchanged.

**Not SCD2.** The lifecycle here is mint-then-revoke — a one-way
`revoked_at` soft close, not a dimension whose value changes over time and
needs history. Do **not** add `valid_from`/`valid_to` to this table; if a
future reviewer suggests it per the repo's SCD2 convention (see
`AGENTS.md`), point them at this paragraph — SCD2 answers "what was this
row's value at time T", which is not a question this table needs to answer
(a credential has exactly one terminal state transition: live → revoked).

## Identity column and casting

`Verify`/`Revoke`/`List` take a plain Go `string` identity, but a consuming
domain's identity column may be a non-text PostgreSQL type (ASS's
`person_id` is `UUID`). `StoreConfig.IdentityCast` lets that domain tell
`auth` to emit `<IdentityColumn> = $N::<IdentityCast>` instead of
`<IdentityColumn> = $N` in generated SQL.

**Resolved: is the cast actually required?** No — verified directly against
a real Postgres (`postgres:16-alpine`, via a throwaway pgxpool spike
mirroring `//libs/go/dbtest`'s container setup) that pgx v5's default
(extended/prepared-statement) query protocol:

- encodes a Go `string` parameter against a `uuid` column with **no**
  explicit cast, for `INSERT`, `SELECT ... WHERE`, and
  `UPDATE ... RETURNING`;
- scans a `uuid` column into a Go `string` destination with **no** explicit
  cast.

All four cases returned correct results with no error. `IdentityCast`
therefore stays in `StoreConfig` as an **optional** escape hatch — for
identity columns whose type pgx cannot infer from query context alone (a
custom domain/enum type, for example), and as cheap insurance against a
future pgx or Postgres version silently regressing the implicit-cast
behavior — rather than as a requirement every UUID-keyed consumer must set.
ASS's task in this plan may still set it explicitly for clarity; that is a
style choice, not a functional requirement.

## Identifier validation

`TableName`, `IdentityColumn`, and `IdentityCast` are interpolated directly
into generated SQL — they cannot be bound query parameters — so
`NewCredentialStore` validates each one against a strict identifier regex
(`^[a-z_][a-z0-9_]*$`) before building any query, rejecting anything else
with a clear construction-time error. This is a hard requirement (SQL
injection surface), not a style nicety.

## OAuth2 client registry — memory vs. Postgres, and its schema contract

`Provider`'s RFC 7591 dynamic client registration (`POST /register`, see
`clients.go`) is backed by a pluggable `ClientRegistry`, exactly parallel
to `CredentialStore` above:

- `NewMemoryClientRegistry()` — an in-process map. This is
  `ProviderConfig.Clients`'s **default** because it is enough for a
  single-replica server.
- `NewPostgresClientRegistry(ctx, ClientRegistryConfig)` — backed by
  Postgres, safe across replicas.

**A multi-replica deployment MUST use `NewPostgresClientRegistry`, not the
memory default.** Each process's memory registry is its own isolated map:
a client that dynamically registers against replica A is completely
unknown to replica B, so the next request that lands on B (a load
balancer gives no affinity guarantee) fails as if the client had never
registered at all. There is no way to make the memory registry safe for
more than one replica — this is not a tuning knob, it is a hard
single-replica constraint.

### Schema contract

Exactly like `mcp_credential` above, `auth` does **not** own, embed, or
run this migration (NFR5) — the consuming domain's own migration tooling
must create this table before the first call to
`NewPostgresClientRegistry`, in the same domain-owned-migration style as
`mcp_credential`:

```sql
CREATE TABLE mcp_oauth_client (
    client_id  TEXT        PRIMARY KEY,
    metadata   JSONB       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

`ClientRegistryConfig.TableName` defaults to `mcp_oauth_client`; like
`StoreConfig.TableName`, it names an **unqualified** table so the
boot-time preflight probe resolves through the same `search_path` the
runtime uses.

### Registration is open

`POST /register` is intentionally **unauthenticated** — this is what RFC
7591 dynamic client registration requires and what every MCP client (Claude
Desktop, GitHub Copilot, opencode) expects to be able to call before it has
any credential at all (see the Context section this issue was scoped from).
Consequently, a client registration by itself confers **no access**: it
only mints a `client_id` (and validates/echoes the client's redirect URIs)
so the client can go on to run `/authorize` — access still requires a
signed-in caller completing that flow (#1642). Do not treat "has a
registered `client_id`" as any kind of authorization signal.

`/register` validates every submitted `redirect_uri` is either `https`,
`http` on loopback (native/CLI MCP clients that run a local callback
listener, e.g. `http://127.0.0.1:PORT/callback`), or a private-use custom
scheme (native app deep links, e.g. `com.example.app:/callback`); it
rejects `javascript:`/`data:`/`vbscript:` outright, since those could turn
`/authorize`'s eventual redirect into script execution rather than a
navigation. On success it mints a random `client_id`, issues no
`client_secret` (this package only registers public PKCE clients — see the
authorization-server metadata's `token_endpoint_auth_methods_supported:
["none"]`), and returns `201` with an RFC 7591
`ClientRegistrationResponse`. Bad input gets `400` with an RFC 7591 error
body (`{"error": "invalid_redirect_uri" | "invalid_client_metadata"}`) —
never a raw Go error string.

## OAuth2 authorization-code + PKCE flow — memory vs. Postgres, and its schema contract

`Provider`'s `/authorize` (`authorize.go`) and `POST /token`
(`token.go`) implement the authorization-code + PKCE flow (RFC 6749 +
PKCE `S256` only — no `plain`, no device-code, no client-credentials).
Between those two requests, a pending authorization code is held in a
pluggable `AuthCodeStore`, exactly parallel to `ClientRegistry` above:

- `NewMemoryAuthCodeStore()` — an in-process map. This is
  `ProviderConfig.AuthCodes`'s **default** because it is enough for a
  single-replica server.
- `NewPostgresAuthCodeStore(ctx, AuthCodeStoreConfig)` — backed by
  Postgres, safe across replicas.

**A multi-replica deployment MUST use `NewPostgresAuthCodeStore`, not the
memory default.** `/authorize` and `/token` can land on different
replicas — the same warning as the OAuth2 client registry above, and for
the same reason: each process's memory store is its own isolated map.

Like the bearer credential (`mcp_credential`), an authorization code is
persisted only as a SHA-256 hash (NFR1) — a leaked table read must not
yield a redeemable code.

`ProviderConfig.AuthCodeTTL` controls how long a minted code stays
redeemable before `/token` rejects it as expired. Defaults to 60 seconds,
per OAuth 2.1 guidance that codes be short-lived.

Both endpoints ignore the `resource` parameter unless `ProviderConfig.Binding`
is set: see "Signing in to one URL".

### Schema contract

Exactly like `mcp_credential` and `mcp_oauth_client` above, `auth` does
**not** own, embed, or run this migration (NFR5) — the consuming domain's
own migration tooling must create this table before the first call to
`NewPostgresAuthCodeStore`:

```sql
CREATE TABLE mcp_auth_code (
    code_hash             TEXT        PRIMARY KEY,
    client_id             TEXT        NOT NULL,
    redirect_uri          TEXT        NOT NULL,
    identity              TEXT        NOT NULL,
    code_challenge        TEXT        NOT NULL,
    code_challenge_method TEXT        NOT NULL,
    expires_at            TIMESTAMPTZ NOT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX mcp_auth_code_expires_at ON mcp_auth_code(expires_at);
```

`AuthCodeStoreConfig.TableName` defaults to `mcp_auth_code`; like
`StoreConfig.TableName`, it names an **unqualified** table so the
boot-time preflight probe resolves through the same `search_path` the
runtime uses.

## URL-bound credentials and codes (opt-in)

`BoundCredentialStore` (`bound.go`) and `BoundAuthCodeStore`
(`bound_authcode.go`) store credentials and sign-in codes that work for exactly
one URL, the `resource`. A domain that does not construct them needs no
migration or configuration. `Provider` uses them only when
`ProviderConfig.Binding` is set.

- `NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: pool})`:
  `MintBound(ctx, identity, resource)` takes the persona from the context
  (`WithPersona`) and refuses an empty resource or persona.
  `Verify(ctx, rawToken, resource)` compares the resource byte for byte, so
  pass the same canonical form to both.
- `NewPostgresBoundAuthCodeStore(ctx, BoundAuthCodeStoreConfig{Pool: pool})`,
  or `NewMemoryBoundAuthCodeStore()` for a single replica.
- Tests can use `authtest.NewBoundCredentialStore()`.

**Expiry is honoured, never set.** `Verify` refuses a credential whose
`expires_at` has passed. NULL never expires by default, so a library-mode
`MintBound` token has no expiry unless the resource server sets
`RequireExpiry`; `krill/mcp` does, so `/mcp` refuses such a token. `MintBound`
leaves it NULL; only `SignInStore` and `MintHandMade` set it.

Set `BoundStoreConfig.RequireExpiry` on a resource server that must refuse a
credential with no recorded expiry, such as one created before lifetimes
existed. Then `Verify` refuses NULL like an expired credential and does not
stamp `last_used_at`. `authtest.BoundCredentialStore` has the same
`RequireExpiry` field. `krill/mcp` sets it for `/mcp`.

**Every refusal looks the same.** Wrong resource, revoked, expired and unknown
tokens all return `ErrInvalidCredential` and leave `last_used_at` alone.

**Resource servers** verify with `BoundTokenVerifier(store, resource)`
(`bound_verify.go`), which is `TokenVerifier` for one URL.

**Never put bound rows in the unbound tables.** A server that only knows
`mcp_credential` checks the hash and `revoked_at`, so it would accept a bound
token everywhere, and one that only knows `mcp_auth_code` would redeem a bound
code for an unbound token. During a rollout or after a rollback both kinds of
server share the database. A down migration must therefore drop bound rows, not
copy them across.

### Signing in to one URL

`ProviderConfig.Binding` (also on `PostgresProviderConfig`) binds each token to
the resource the client asks for (RFC 8707). It is nil by default, and then the
`resource` parameter is ignored. These three fields are required:

```go
Binding: &auth.ResourceBinding{
    Classify:    classify,    // func(resource string) (auth.ResourceKind, string)
    Credentials: boundCreds,  // NewBoundCredentialStore
    AuthCodes:   boundCodes,  // NewPostgresBoundAuthCodeStore
}
```

`Classify` returns `ResourceBound` with the canonical URL, `ResourceUnbound`, or
`ResourceInvalid`. An absent or empty resource is always unbound.

| Requested resource | `/authorize` | `/token` |
|---|---|---|
| Bound | Code saved only in the bound store | Mints through `BoundCredentialStore`. The exchange may name the same URL in any spelling, or no resource |
| Unbound or absent | As without `Binding` | As without `Binding`, but refused if the exchange names a bound URL |
| Invalid, or sent more than once | Redirects with `error=invalid_target`, no code | `400 invalid_target`, no token |

- `/token` checks the resource after the code, so a bad code always gets
  `invalid_grant`. A refused exchange uses the code up.
- A POST to either endpoint must name the resource in its form body. Any
  `resource` in the URL query, even one that is empty or matches the body, is
  refused with `invalid_target`, and so is a query that cannot be fully parsed.
- `GET /authorize` refuses a query it cannot fully parse with
  `invalid_request`, because the unreadable part might be the resource.
- Bound credentials need a persona. If `Resolver` supplies none (see
  `PersonaCaller`), a bound sign-in gets `access_denied`.
- Bound tokens carry no `expires_in` or `refresh_token`, unless
  `ResourceBinding.SignIns` is set (see "Turning renewal on").

`RequireBound: true` stops issuing unbound credentials, for a server that no
longer accepts them. It is off by default. When set:

- `/authorize` answers an absent, empty or unbound resource with
  `invalid_target`, before the consent page.
- `/token` answers an unbound code issued earlier with `invalid_target` and
  issues no token. A bound code still needs no resource in its exchange.
- Self-serve `POST /credentials` answers `400 invalid_target`. Listing and
  revoking are unchanged, so old unbound credentials can still be revoked.

It does not revoke existing credentials.

**Order of rollout.** Set `Binding` only once every server that accepts the
bound URLs verifies with `BoundCredentialStore.Verify`.

### Schema contract

The consuming domain owns this migration too:

```sql
CREATE TABLE mcp_bound_credential (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    identity     TEXT        NOT NULL,
    token_hash   TEXT        NOT NULL UNIQUE,
    persona      TEXT        NOT NULL CHECK (persona <> ''),
    resource     TEXT        NOT NULL CHECK (resource <> ''),
    origin       TEXT        NOT NULL,
    name         TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ,
    expires_at   TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);
CREATE INDEX mcp_bound_credential_token_hash ON mcp_bound_credential(token_hash) WHERE revoked_at IS NULL;
CREATE INDEX mcp_bound_credential_identity ON mcp_bound_credential(identity);

CREATE TABLE mcp_bound_auth_code (
    code_hash             TEXT        PRIMARY KEY,
    client_id             TEXT        NOT NULL,
    redirect_uri          TEXT        NOT NULL,
    identity              TEXT        NOT NULL,
    code_challenge        TEXT        NOT NULL,
    code_challenge_method TEXT        NOT NULL,
    expires_at            TIMESTAMPTZ NOT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    persona               TEXT,
    resource              TEXT        NOT NULL CHECK (resource <> '')
);
CREATE INDEX mcp_bound_auth_code_expires_at ON mcp_bound_auth_code(expires_at);
```

`TableName` overrides either name. Both constructors check that the table
exists with every column they use.

### Renewable sign-ins: schema contract

`SignInStore` (`signin.go`) stores sign-ins whose one-hour access tokens are
renewed with a renewal token. A domain that does not set
`ResourceBinding.SignIns` needs none of this. It adds to the tables above:

```sql
CREATE TABLE mcp_sign_in (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    identity        TEXT        NOT NULL,
    persona         TEXT        NOT NULL CHECK (persona <> ''),
    resource        TEXT        NOT NULL CHECK (resource <> ''),
    client_id       TEXT        NOT NULL CHECK (client_id <> ''),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_renewed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ended_at        TIMESTAMPTZ,
    end_reason      TEXT        CHECK (end_reason IN ('revoked', 'reused')),
    CHECK ((ended_at IS NULL) = (end_reason IS NULL))
);
CREATE INDEX mcp_sign_in_identity ON mcp_sign_in(identity) WHERE ended_at IS NULL;

ALTER TABLE mcp_bound_credential
    ADD COLUMN sign_in_id UUID REFERENCES mcp_sign_in(id),
    ADD CONSTRAINT mcp_bound_credential_sign_in_expires
        CHECK (sign_in_id IS NULL OR expires_at IS NOT NULL);
CREATE INDEX mcp_bound_credential_sign_in ON mcp_bound_credential(sign_in_id) WHERE sign_in_id IS NOT NULL;

CREATE TABLE mcp_renewal_token (
    token_hash    TEXT        PRIMARY KEY,
    sign_in_id    UUID        NOT NULL REFERENCES mcp_sign_in(id),
    seq           BIGINT      NOT NULL CHECK (seq > 0),
    credential_id UUID        NOT NULL UNIQUE REFERENCES mcp_bound_credential(id),
    used_at       TIMESTAMPTZ,
    replaced_at   TIMESTAMPTZ,
    replaced_by   BIGINT      CHECK (replaced_by > seq),
    UNIQUE (sign_in_id, seq),
    CHECK ((replaced_at IS NULL) = (replaced_by IS NULL)),
    CHECK (used_at IS NULL OR replaced_at IS NOT NULL)
);

-- For named bound credentials.
CREATE UNIQUE INDEX mcp_bound_credential_identity_name_live
    ON mcp_bound_credential(identity, name)
    WHERE revoked_at IS NULL AND name IS NOT NULL;
```

- One `mcp_renewal_token` row is one issued pair: `credential_id` is the access
  token issued with it, `seq` is the pair's order within the sign-in, and
  `replaced_by` is the `seq` of the pair that replaced it.
- **Never write a renewal token to `mcp_credential` or `mcp_bound_credential`.**
  A server would accept it as a bearer token.
- Keep replaced renewal tokens and access rows while their sign-in lives:
  detecting late reuse of a renewal token needs both.
- `BoundCredentialStore` works with or without these additions.
- Tests can use `authtest.NewSignInStore(creds)`, whose access tokens `creds`
  verifies. `SetClock` moves the time for both.
- A down migration must revoke the access tokens of every sign-in it drops.

`SignInStoreConfig` can override all three table names, and
`NewPostgresSignInStore` checks each table for every column it uses.

### Turning renewal on

Renewal is opt-in and off by default. Set `ResourceBinding.SignIns` only after
every server that accepts the bound URLs verifies with
`BoundCredentialStore.Verify`, as for `Binding` itself:

```go
store, err := auth.NewPostgresSignInStore(ctx, auth.SignInStoreConfig{Pool: pool})
if err != nil { return err }
Binding: &auth.ResourceBinding{
    Classify:    classify,
    Credentials: boundCreds,
    AuthCodes:   boundCodes,
    SignIns:     store, // enables renewal
},
```

With it set:

- A bound code's exchange at `/token` returns `access_token`, `token_type`
  `Bearer`, `expires_in` (3600) and `refresh_token`. The access token works for
  one hour (`Verify` refuses it after that), and the sign-in lapses after 30
  days without a renewal.
- `POST /token` with `grant_type=refresh_token`, `refresh_token` and
  `client_id` renews the sign-in. The resource is read from the form body only:
  omit it, or name the sign-in's own URL in any spelling. A different URL, a
  repeated `resource`, or a `resource` in the URL query gets `invalid_target`
  and issues nothing. Every other refusal, including an unknown, lapsed or
  revoked token and a wrong `client_id`, is the same `invalid_grant`.
- A store failure is a 5xx. Clients discard their sign-in on `invalid_grant`,
  so it is never used for a database error.
- `grant_types_supported` lists `refresh_token`, and a client registering it is
  kept to it. Without `SignIns`, `refresh_token` gets `unsupported_grant_type`.
- `GET /credentials` lists each live sign-in once, with its `resource`,
  `last_used_at` and `lapses_at`, and leaves out its hourly access tokens.
  `DELETE /credentials/{id}` with a sign-in's id ends the sign-in and refuses
  its tokens at once.

Without `SignIns` none of this applies: bound tokens minted by `MintBound` have
no expiry and no renewal, and the token endpoint is unchanged. This is library
mode only; `/mcp` refuses a bound token with no expiry (`RequireExpiry`).

## Caller resolution and the sign-in redirect

`ProviderConfig.Resolver` (a `CallerResolver`, `resolver.go`) is how
`/authorize` learns who the caller already is — see that interface's doc
comment for the hard rule: it must only read an identity the consuming
domain's own sign-in flow already established (a session cookie, a trusted
proxy header, etc.), never perform a fresh IdP round trip itself.

When `Resolver.ResolveCaller` reports `ok == false`, `/authorize` redirects
to `ProviderConfig.SignInURL` (if set — otherwise it 401s) with the exact
original `/authorize` request, query string intact, carried in a query
parameter named by `ProviderConfig.SignInReturnParam` (defaults to
`"next"` — see that field's doc for why this defaults to ASS's own
`?next=` convention rather than an auth-invented name). The consuming
domain's sign-in flow is expected to redirect back to that URL once the
caller is signed in, and `/authorize` re-runs from the top — this is a
plain redirect round trip, not a callback URL this package calls itself.

## Consent page

Client registration is open to anyone, and a signed-in browser would answer a
crafted `/authorize` link by itself. So `GET /authorize` never issues a code:
it shows a page naming the app, where access will be sent, the service and the
user's role. Only `POST /authorize` from that page issues a code; **Don't
allow** returns `error=access_denied` to the client. The page appears on every
sign-in; no approval is remembered.

- The form token must match an `HttpOnly` cookie (`__Host-` prefixed on https),
  so another site or a sibling subdomain cannot submit the form. It needs no
  server-side state, so any replica can answer.
- The client name is self-asserted and shown as such. The redirect host is the
  trustworthy part and is always shown.
- The service shown is `ProviderConfig.Resource`. For a sign-in bound to one URL
  it is that URL in canonical form, filters included.
- The page runs no scripts and refuses framing. A host app must not weaken
  its `Content-Security-Policy` or `X-Frame-Options` headers.
- Both methods must reach the provider: `Provider.Mount` registers `GET` and
  `POST /authorize`.

Tests that need a code use `authtest.Decide` to answer the page.

## Self-serve credential API (no OAuth2 dance, no DB access)

`Provider.MountSelfServe(mux)` registers a small REST surface — `POST
/credentials` (mint), `GET /credentials` (list), `DELETE /credentials/{id}`
(revoke) — authenticated the same way `/authorize` is, via
`ProviderConfig.Resolver` reading the caller's already-established session.
It exists for exactly one case: an operator who has signed in through the
browser once and wants a static bearer token to hand to an MCP client that
cannot (or should not have to) run the OAuth2 authorization-code + PKCE
flow itself — a headless script, a CI job, or any other harness with no
interactive browser step. This is the same `CredentialStore.Mint` "Usage"
below already documents calling directly against a DB pool — `MountSelfServe`
just exposes it as an HTTP endpoint instead, so minting a token never
requires DB access, only a signed-in browser session.

It is deliberately **opt-in and separate from `Mount`**: a domain that only
wants the OAuth2 flow is not forced to also expose a script-friendly
PAT-minting API. A domain that wants both calls both on the same mux:

```go
provider.Mount(mux)
if err := provider.MountSelfServe(mux); err != nil {
    log.Fatal(err) // only fails if ProviderConfig.Resolver is nil
}
```

Unlike `/authorize`, an unresolved caller here gets a plain `401
{"error":"unauthenticated"}`, never a `SignInURL` redirect — this is a JSON
API a script or `fetch()` call hits directly, not a browser navigation.
Concretely, an operator gets a token by signing into the consuming domain's
own web UI once, then running (from that same browser session, or via any
HTTP client that carries the session cookie):

```
curl -X POST https://ui.example.com/credentials --cookie "<session cookie>"
# {"token":"...","id":"...","created_at":"..."}
```

The response's `token` is shown exactly once (`GET /credentials` never
renders it again, only metadata) — the same one-time-display contract
`CredentialStore.Mint` itself has.

With `ProviderConfig.Binding` set, `GET` also lists the caller's URL-bound
credentials, each with a `resource` and an `expires_at` field, and `DELETE`
revokes them. `POST` creates an unbound credential unless
`ResourceBinding.HandMadeLifetime` is set.

### Hand-made bound credentials (opt-in)

With `ResourceBinding.HandMadeLifetime` > 0, `POST /credentials` creates a
credential bound to one URL that expires that long after creation. It has no
renewal token and cannot be renewed. The request body (form-encoded) must name
exactly one resource:

```
curl -X POST https://ui.example.com/credentials --cookie "<session cookie>" \
  --data-urlencode "resource=https://mcp.example.com/mcp?personas=spec"
# {"token":"...","id":"...","created_at":"...","resource":"...","expires_at":"..."}
```

A missing, repeated, unbound or query-borne resource gets `400` with
`error` (`resource_missing`, `resource_repeated`, `resource_not_bound`,
`resource_in_query`, `invalid_body`) and `error_description`; nothing is
stored. The token is shown once. Zero `HandMadeLifetime` keeps creation
unbound, so enabling `Binding` alone does not change `POST`.

The library mint is `BoundCredentialStore.MintHandMade(ctx, identity,
resource, name, origin, expiresAt)`. A non-empty `name` is unique among live
credentials of an identity (`ErrCredentialNameTaken`). An expired credential
of that name is revoked in the same transaction, so the name is reusable.
Unnamed credentials (`name == ""`) never collide.

To turn it on, set `Binding.HandMadeLifetime` to the desired lifetime
(krill uses 30 days) and make sure every server that accepts the bound URLs
verifies tokens with `BoundCredentialStore.Verify`, which refuses expired rows.

## Split authorization-server / resource-server binaries

Some consumers run their OAuth2 authorization server and their MCP
resource server as two separate processes — e.g. because only one process
holds the caller's session cookie `Resolver` needs (see
`audience_score_system/web` vs. `audience_score_system/mcp`, issue #1646).
For that shape, the resource-server binary must NOT construct a full
`Provider`: `Provider` requires a `CallerResolver` and `CredentialStore` it
may not have, and `Provider.Mount` would also wire `/authorize`, `/token`,
and `/register`, which a pure resource server must never serve (it has no
session to resolve a caller from).

Use these instead, on the resource server's own mux:

```go
meta := auth.ProtectedResourceMetadataConfig{
    Resource:            "https://mcp.example.com",  // this resource server's own URL
    AuthorizationServer: "https://auth.example.com", // the OTHER process's Provider.Issuer
    ResourceName:        "Example MCP",
}
opts := auth.ResourceServerBearerOptions(meta) // 401s carry resource_metadata
guarded := auth.RequireBearerToken(credentials, opts)(mcpHandler)

// /healthz + /.well-known/oauth-protected-resource outside the guard.
mux := auth.NewResourceServerMux(meta, map[string]http.Handler{"/": guarded})
```

Every MCP server in this repo (krill, audience_score_system, whagent_net,
manmanv2) must build its mux this way: a resource server that skips the
metadata route makes MCP clients fall back to asking for a manual bearer
token. A resource server that verifies tokens against an external IdP
(manmanv2 → Keycloak) uses the same helpers with that IdP as
`AuthorizationServer`.

`credentials` is the same `CredentialStore` (backed by the same
`mcp_credential` table) the authorization-server process's `Provider`
mints against via its own `ProviderConfig.Credentials` — the two processes
share this table (and, for a multi-replica authorization server, the
Postgres-backed `ClientRegistry`/`AuthCodeStore` above) but nothing else;
see `audience_score_system/ARCHITECTURE.md` "MCP server: caller
authentication" → "Split across two binaries" for a worked example
end to end, including the exact discovery chain an MCP client drives
across both processes.

## Usage

```go
package main

import (
    "context"
    "log"

    "github.com/whale-net/everything/libs/go/auth"
    "github.com/jackc/pgx/v5/pgxpool"
)

func main() {
    ctx := context.Background()
    pool, err := pgxpool.New(ctx, "" /* reads PG_DATABASE_URL via //libs/go/db, or pass explicitly */)
    if err != nil {
        log.Fatal(err)
    }

    // Generic consumer.
    store, err := auth.NewCredentialStore(ctx, auth.StoreConfig{Pool: pool})
    if err != nil {
        log.Fatalf("auth: %v — apply your domain's mcp_credential migration first", err)
    }

    rawToken, cred, err := store.Mint(ctx, "my-service-account")
    if err != nil {
        log.Fatal(err)
    }
    // Show rawToken to the operator now — it is never recoverable again.
    log.Printf("minted credential %s for %s", cred.ID, cred.Identity)

    identity, cred, err := store.Verify(ctx, rawToken)
    if err != nil {
        log.Fatal("invalid or revoked credential")
    }
    log.Printf("verified as %s (last used %v)", identity, cred.LastUsedAt)

    if err := store.Revoke(ctx, cred.ID, identity); err != nil {
        log.Fatal(err)
    }
}
```

ASS-shaped consumer (Person UUID identity):

```go
store, err := auth.NewCredentialStore(ctx, auth.StoreConfig{
    Pool:           pool,
    IdentityColumn: "person_id",
    IdentityCast:   "uuid",
})
```

## Setup

1. Apply your domain's own migration creating the schema above (see
   "Schema contract"). This library does not ship or run migrations
   (NFR5) — see `tools/app_registry/migrate/schema/migrations/012_ui_sessions.up.sql`
   and `manmanv2/migrate/migrations/032_ui_sessions.up.sql` for how
   `htmxauth`'s adopting domains do this for `ui_sessions`; mirror that
   pattern for `mcp_credential`.
2. Construct a `*pgxpool.Pool` (see `//libs/go/db`).
3. Call `auth.NewCredentialStore` — it preflights the configured table
   and returns an error naming it if the migration has not been applied.

## Testing

Pure-Go unit tests cover, no database required, run via
`bazel test //libs/go/auth/...`:

- `credential_test.go` — token generation, hashing parity with ASS's
  current `hashToken`, `StoreConfig` defaults, and identifier validation.
- `provider_test.go` — `NewProvider` validation (`Issuer`/`Resource` must
  be absolute URLs, required fields), `validateAbsoluteURL`/
  `isLoopbackHost`.
- `metadata_test.go` — protected-resource and authorization-server
  metadata's exact JSON shape (against an `httptest`-mounted `*Provider`),
  CORS + `OPTIONS` handling, the metadata/route drift guard (every
  advertised endpoint URL actually routes, not 404), and the full
  protected-resource → authorization-server → `/register` bootstrap chain
  in one test (the NFR4 sequence every MCP client runs).
- `clients_test.go` — `NewMemoryClientRegistry`'s register/get round trip
  and cross-instance isolation, `validateRedirectURI`'s allow/reject
  cases, and `/register`'s full happy-path and RFC 7591 rejection-body
  behavior (asserting no raw Go error text ever reaches the response).

- `bound_test.go` — the `authtest` and in-memory bound stores, against the
  shared rules in `bound_contract_test.go`, and which origin each endpoint
  records.
- `signin_test.go` — the `authtest` sign-in store against the shared rules in
  `signin_contract_test.go`, and the exact instants at which tokens lapse.
- `resource_binding_test.go` — sign-in with `Binding` set, and that the
  `resource` parameter changes nothing without it.
- `resource_query_test.go` — a POST whose URL query names a resource is refused
  with `Binding` set and unaffected without it.

Integration tests against a real Postgres (`//go:build integration`, using
`//libs/go/dbtest`) cover what pure-Go tests cannot:

- `credential_integration_test.go` — both a generic `identity TEXT` table
  and an ASS-shaped `person_id UUID` table, proving the full
  mint/verify/revoke/list lifecycle and the preflight failure path against
  real SQL.
- `clients_integration_test.go` — the `mcp_oauth_client` preflight
  failure/success path, the guarantee `NewMemoryClientRegistry` cannot
  give at all (a client registered via one `NewPostgresClientRegistry`
  instance ("replica A") is retrievable via a second, separately
  constructed instance sharing the same database ("replica B")), and a
  concurrent-registration race test (many goroutines calling `Register`
  against one registry at once, asserting every `client_id` is distinct,
  every row persists, and none is lost to the primary-key-constrained
  `INSERT`).
- `bound_integration_test.go` — the same `bound_contract_test.go` rules against
  the Postgres bound stores, and that the unbound stores refuse bound tokens
  and codes in a shared database.
- `signin_integration_test.go` — the same `signin_contract_test.go` rules against
  the Postgres sign-in store, concurrent renewals in each order, and the bound
  on lock waits.
- `resource_binding_integration_test.go` — a replica with `Binding` and one
  without, sharing a database.

Run explicitly (requires a working Docker daemon):

```sh
bazel test //libs/go/auth:auth_integration_test --test_output=all
```

## License

Part of the Everything monorepo.

## Setting up an app: `NewPostgresProvider`

Every MCP app builds its authorization server the same way: the hosting UI
calls `NewPostgresProvider(ctx, PostgresProviderConfig{...})` with a
`CallerResolver` over its own sign-in session, mounts the returned Provider,
and the MCP verifies bearer tokens with the returned `CredentialStore`
(`RequireBearerToken`). Do not hand-wire the stores. An MCP that must act as
the user against a backend adds `libs/go/grpcauth/grantflow` (consent gate on
`/authorize` + per-request token exchange); see `manmanv2/ui/mcp_auth.go`.
