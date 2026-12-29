# The filtered `/mcp` endpoint

`krill/mcp` serves every krill tool at one endpoint, `/mcp`, narrowed by the
URL's query. It sits beside the original mounts (`/mcp/spec`, `/mcp/design`,
`/mcp/work`, `/mcp/ops`), which keep their own tools, doors and metadata until
they are removed. The code is `krill/mcp/server/endpoint.go`.

**Sign-in for `/mcp` issues a token bound to the requested URL.** The token is
accepted only at that exact URL; see
[`20-krill-ui-mcpauth-front-door.md`](20-krill-ui-mcpauth-front-door.md)
"URL-bound sign-in". A whagent-net agent token that names the URL also works.

## Filters

| URL | Tools |
|-----|-------|
| `/mcp` | every tool, each once |
| `/mcp?personas=spec,design` | the union of the named sets: `spec`, `design`, `work`, `ops` |
| `/mcp?mode=readonly` | only tools that change nothing; combines with `personas` |

- `krill/mcpurl` owns the rules, shared by the MCP server and sign-in so the
  two cannot disagree. An unknown, empty or repeated part is an error, never a
  wider filter. `/mcp?` with nothing after the `?` is the unfiltered URL.
- `tools.Catalog` builds one server per filter from the bundles the original
  mounts use. Every set includes `get_scope` and `list_products`, and
  `init_session` when one of its tools needs a krill session.
- A tool's own persona check still applies: a filter narrows what is offered
  and never grants access.

## How read-only is enforced

`?mode=readonly` leaves out every tool not registered as a pure read, and
Postgres refuses a write from any tool that is wrongly registered as one.

- `tools.Catalog` gives read-only servers their own store, sessions, querier
  and assembler, all derived from `store.Store.ReadOnly`. Every statement and
  explicit transaction made through them runs in a `BEGIN READ ONLY`
  transaction, including one started after the tool has returned.
- It uses the normal pool and adds no connections. No connection or session
  setting is involved, so reused and re-established connections are covered,
  and so is a connection pooler that shares sessions between clients, should a
  deployment have one.
- **It fails closed.** Each transaction starts by checking that
  `transaction_read_only` is on. If that cannot be confirmed, the statement is
  not sent and the tool call fails. There is no fallback to a writable
  transaction, and other URLs are unaffected.
- **A refused write logs one ERROR** with the tool's name: register that tool
  with `RegisterSideEffectRead` or a write registration instead. A write
  started without the call's context is still refused, but its log line has no
  tool name.
- Credential checks and the credential's last-used time do not go through this
  store and still write.

The limit: this guards against a tool that writes by mistake. SQL that itself
ends the transaction can still write, because the database role may. Only a
separate role without write privileges would prevent that.

A new tool must reach the database only through the dependencies its
registration function is given. A pool or store obtained any other way is not
guarded.

## What happens to a request

1. **Filter.** An invalid one gets 400 naming the invalid part, with or
   without a token.
2. **Token.** It must be for exactly this URL. Its shape picks the door:
   - **Opaque token:** `auth.BoundCredentialStore` must know it as bound to
     this URL.
   - **JWT from whagent-net's issuer:** see "Agent tokens" below.

   Anything else gets 401: no token, an unbound token, a token for a wider or
   narrower URL, a revoked or expired one, and any other JWT.
3. **Session header.** A request carrying `Mcp-Session-Id` gets 404.
4. **Tools.** The filter's server handles the call.

**The URL a token is bound to** is the canonical spelling under
`KRILL_MCP_PUBLIC_URL`, never one derived from the `Host` header. Slug order,
repeated slugs, parameter order and percent-encoding do not matter.

**Bound tokens do not work on the original mounts.** They live in their own
table (see [`20-krill-ui-mcpauth-front-door.md`](20-krill-ui-mcpauth-front-door.md)),
which the original mounts' store never reads.

**Why any session id is refused.** The endpoint is stateless and never issues
one, so an id can only have come from somewhere else. Refusing them all keeps
an MCP session usable only at the URL that opened it, on every replica, with
no shared state.

## Agent tokens

whagent-net uses the tool server's configured URL as a token's audience, spelled
as configured. `/mcp` therefore reads the audience before verifying it, requires
exactly one, and resolves it with the same `mcpurl` rules as a person's token.
Only if it names the requested URL is the token verified, against that same
audience string, so nothing read early counts until the signature holds.

- An audience that is the base address, an original mount or another filter is
  refused with 401. The original mounts accept only the base address, so a
  `/mcp` token is refused there.
- The caller is the `agent` persona, as on the original mounts: it can never
  call an operator-only tool, and `?mode=readonly` limits it to pure reads.
- These tokens carry their own expiry and use no krill credential table.

## Discovery

A 401 points to
`<public URL>/.well-known/oauth-protected-resource/mcp`, with the request's
query. That document needs no token. Its `resource` repeats the filters as the
client wrote them, not in canonical form, because clients compare it with the
URL they used. The metadata at `/.well-known/oauth-protected-resource` and the
original mounts' challenges are separate and unchanged.

## When it cannot verify

Each of these logs one WARNING at boot and leaves the original mounts working:

- migration `040_mcp_bound_credential` has not been applied. `/mcp` refuses
  every opaque token; agent tokens are unaffected.
- `KRILL_MCP_PUBLIC_URL` is unset or not an absolute http(s) URL. `/mcp` refuses
  every token, and the 401 has no metadata to point to.

Without `KRILL_MCP_WHAGENT_JWKS_URL` and `KRILL_MCP_WHAGENT_ISSUER`, `/mcp`
refuses every JWT. That is a normal configuration and logs nothing.

## Observability

The request span carries `krill.mcp.filter`, the canonical filter (empty when
unfiltered). The token is never recorded.
