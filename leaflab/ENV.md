# LeafLab — Environment Variables

> Read this when configuring, deploying, or debugging the LeafLab domain as a whole. Per-component variables (auth, session, listen addresses) live in each component's own `ENV.md` — see `api/ENV.md`, `migrate/ENV.md`, `ui/ENV.md`.

## Postgres MCP (Claude Code plugin)

`.mcp.json` at the plugin root (`leaflab/plugin/data/.mcp.json`, symlinked to
`.agents/plugins/leaflab-data` — see `.claude-plugin/marketplace.json`) wires
up three read-restricted (`--access-mode=restricted`) crystaldba
`postgres-mcp` servers via `uvx`, one per environment, following
`tools/app_registry`'s and `audience_score_system/plugin/data`'s identical
plugin pattern:

| Server | Connection |
|---|---|
| `leaflab-pg-tilt` | Hardcoded to the local default (`postgres://postgres:password@localhost:5432/leaflab`) — not a secret |
| `leaflab-pg-dev` | `LEAFLAB_DEV_DATABASE_URI` (shell env var, not set by default) |
| `leaflab-pg-prod` | `LEAFLAB_PROD_DATABASE_URI` (shell env var, not set by default) |

This replaces the old ad-hoc `postgres-leaflab` entry that used to live
directly in the repo-root `.mcp.json` (tilt only, no dev/prod split).

## Setup help

Setup help spans three LeafLab components and whagent-net: `leaflab-ui`
(`LEAFLAB_SETUP_HELP_*`, `OIDC_ISSUER`; see `ui/ENV.md`), `leaflab-mcp`
(`LEAFLAB_MCP_WHAGENT_JWKS_URL`, `LEAFLAB_MCP_WHAGENT_ISSUER`,
`LEAFLAB_MCP_WHAGENT_AUDIENCE`; see `mcp/ENV.md`), `leaflab-api`
(`LEAFLAB_API_WHAGENT_JWKS_URL`, `LEAFLAB_API_WHAGENT_ISSUER`,
`LEAFLAB_API_WHAGENT_CLAIM_AUDIENCE`, `GRPC_OIDC_ISSUER`; see `api/ENV.md`),
and whagent-net (`WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`,
`WHAGENT_OIDC_ISSUER`, `WHAGENT_ISSUER`; see `../whagent_net/ENV.md`).
Per-environment steps, missing-dependency symptoms and the enable gate are in
[SETUP-HELP.md](SETUP-HELP.md).
