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
  carries no human profile. `/mcp` does not accept such tokens today, but the
  rule stays so that it can: `krill/caller` records both the acting and the
  on-behalf-of subject from the same claim (LB4).

`RegisterRead` (`registry.go`) admits every persona. `RegisterWrite` takes a
per-tool allow-list -- see "The design-session MCP surface".

**Credentials not tied to a URL.** `krill/ui` still mounts `libs/go/auth`'s
self-serve API (`POST /credentials`), which mints unbound credentials. `/mcp`
refuses them. Migration `041_revoke_unbound_mcp_credentials` revoked every one
that was live when it ran.
