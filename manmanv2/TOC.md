# ManManV2 — TOC

Active game server orchestration platform. Split-plane architecture: cloud control plane + bare-metal host managers.

## Start Here

- [README.md](README.md) — Local development setup, quick start, and workflow
- [ABOUT.md](ABOUT.md) — What ManManV2 is and why it exists
- [ARCHITECTURE.md](ARCHITECTURE.md) — Split-plane design, component relationships, data flow
- [PRODUCT.md](PRODUCT.md) — Vision, personas, capability map, load-bearing decisions, and milestone roadmap. Rendered by `krill/render` from krill prod (Product `manmanv2`); do not hand-edit — see [krill/render/README.md](../krill/render/README.md)
- [AUTH.md](AUTH.md) — UI login/sessions, gRPC auth, role-based UI gating, and what's actually enforced vs. cosmetic

## Components

- [ui/README.md](ui/README.md) — UI overview, handler patterns, and the M10 page structure (each page/state with its render tests and the unsupported-control scan)
- [ui/ROUTES.md](ui/ROUTES.md) — Inventory of every UI route and sub-route with its M10 workspace home (enforced by `routes_audit_test.go`)
- [ui/DESIGN_SYSTEM.md](ui/DESIGN_SYSTEM.md) — daisyUI 5 / htmx 4 design system: shared components (fields, editors, tree rows, status/time, deployment header/rail, workspace shell), error/toast rules, banned classes and shrink-only lint allowlists, screenshot evidence (`bazel run //manmanv2/ui/screenshot -- <page-key>`)
- [ui/design/wireframes/README.md](ui/design/wireframes/README.md) — Clickable design wireframes for the UI redesign (assembled by `//tools/wireframe`)
- [ui/design/wireframes-spa/README.md](ui/design/wireframes-spa/README.md) — SPA workspace proposal: game/config/deployment tree with quick look, config and deployment pages
- [ui/design/wireframes-spa/SAVE_SAFETY.md](ui/design/wireframes-spa/SAVE_SAFETY.md) — save-safety model for every editor (versions, conflicts, history, soft delete), backend pieces, known bugs, and the no-data-loss test plan
- [ui/HANDLER_MIGRATION.md](ui/HANDLER_MIGRATION.md) — Migrating handlers to the current pattern
- [processor/README.md](processor/README.md) — Event processor overview
- [processor/VERIFICATION.md](processor/VERIFICATION.md) — Verifying processor behavior
- [log-processor/README.md](log-processor/README.md) — Log processing pipeline
- [migrate/README.md](migrate/README.md) — Control-plane migration runner and the importable `migrate/schema` migration embed
- [host/DEPLOYMENT.md](host/DEPLOYMENT.md) — Bare metal host manager deployment
- [host/RESOLVER.md](host/RESOLVER.md) — Self-updating docker-compose deployment: resolver sidecar polls App Registry and redeploys `host-manager` automatically

## Configuration

- [ENV.md](ENV.md) — Platform-wide environment variables (gRPC auth, database, infrastructure)
- [ui/ENV.md](ui/ENV.md) — UI service environment variables
- [api/S3_CONFIG.md](api/S3_CONFIG.md) — S3/object storage configuration

## Shared Libraries

- [../../libs/go/grpcauth/README.md](../../libs/go/grpcauth/README.md) — gRPC JWT authentication (server interceptors + client credentials)
- [../../libs/go/htmxauth/README.md](../../libs/go/htmxauth/README.md) — OIDC login, cookie and DB-backed sessions, access token forwarding
- [../../libs/go/db/README.md](../../libs/go/db/README.md) — PostgreSQL connection pool (`PG_DATABASE_URL`)

## Testing

- [testdata/README.md](testdata/README.md) — Test fixtures and test data patterns
- [testdata/BAZEL_LIMITATION.md](testdata/BAZEL_LIMITATION.md) — Known Bazel limitation with testdata

## Design Docs

- [docs/DESIGN_UI_REDESIGN.md](docs/DESIGN_UI_REDESIGN.md) — UI redesign: decisions, assumed-but-unbuilt functionality, TBDs (draft; wireframes are layout source of truth)
- [docs/DESIGN_SGC_ENV_OVERRIDES.md](docs/DESIGN_SGC_ENV_OVERRIDES.md) — Per-deployment env var overrides: Option B accepted, not scheduled
- [ENV.md](ENV.md) § MCP server — env vars for `manmanv2/mcp` (persona-authorized MCP server over the control API; scaffold)

## Archive

Self-registration feature docs in [docs/ARCHIVE/](docs/ARCHIVE/) — feature complete, archived for reference.
