# The MCP spec surface (FR10/NFR1, issue #2494)

`krill/mcp` exposes the FR5-FR9 scoped-slice query (`krill/slice.Querier`,
above) over MCP, so any MCP-capable harness (Claude Code today) reaches
it with no krill-specific harness code -- FR10's own wording.

**Four thin-wrapper tools.** `krill/mcp/tools/slice.go`
registers `get_feature_set_slice` (FR5), `get_feature_slice` (FR6),
`get_requirement_slice` (FR7), and `get_product_slice` (FR8) — each takes
a single surrogate id (LB2) and calls the matching `slice.Querier` method
directly, returning its `slice.Document` **unchanged**. This is LB7's
"M1's MCP tool is a thin wrapper over it, not the thing itself" applied
literally: no tool file defines its own output struct, so the MCP
response and `api`'s own `GET /slices/...` HTTP response are the same
Go value serialized twice, never two independently-maintained shapes that
could silently drift. Together they are the `spec` tool set, which
[`38-filtered-mcp-endpoint.md`](38-filtered-mcp-endpoint.md) serves at `/mcp`
beside the `design`, `work` and `ops` sets. It holds no write tool.

**Authorized by persona (NFR1).** `krill/mcp/server/auth.go`'s
`PersonaMiddleware` resolves each call to a `Persona` and refuses a call with
none. Authorization never depends on an individual identity, so there is no
person table anywhere in `krill/mcp`.

- A person's credential carries the persona (`swarm_operator` or `reader`)
  that `krill/ui` resolved from their Keycloak realm roles at sign-in.
- A verified whagent-net claim is always `PersonaAgent`, because a claim
  carries no human profile. `krill/caller` records both the acting and the
  on-behalf-of subject from the same claim (LB4).

**Getting a static token for a non-OAuth2 MCP client.** `krill/ui` mounts
`libs/go/auth`'s self-serve credential API
(`Provider.MountSelfServe`, `krill/ui/main.go`'s `setupRoutes`) alongside
the OAuth2 endpoints: `POST /credentials` mints a bearer credential for the
signed-in user's session, `GET /credentials` lists their own (never showing
the raw token again), `DELETE /credentials/{id}` revokes one. This is for a
harness that cannot or should not run the authorization-code + PKCE flow
itself (a headless script, a non-MCP-aware HTTP client). krill turns on
`ResourceBinding.HandMadeLifetime` (30 days) and `RequireBound`, so a
credential made here is bound to the one `/mcp` URL named in the form body
(`resource=`), expires 30 days after creation and cannot be renewed. The token
is refused at every other URL, the base address included. Unbound credentials
are not minted, and migration `042_revoke_unbound_mcp_credentials` revoked
every one that was live, so no original mount (`/mcp/spec` and the rest)
accepts a token any more. See `libs/go/auth/README.md`'s "Self-serve
credential API" and "Hand-made bound credentials" sections for the full
contract, and `krill/README.md`'s "Creating a credential for a script".

`RegisterRead` (`registry.go`) admits every persona. `RegisterWrite` takes a
per-tool allow-list -- see "The design-session MCP surface".

**Credentials not tied to a URL.** No credential is unbound any more: the
self-serve API and the sign-in both bind to one `/mcp` URL, and `/mcp` refuses
an unbound token. Migration `042_revoke_unbound_mcp_credentials` revoked every
unbound credential that was live when it ran.
