# Build System & Infrastructure — TOC

Cross-cutting documentation for the Bazel build system, release pipeline, and infrastructure tooling.

## Setup & Development

- [SETUP.md](SETUP.md) — Prerequisites, installation, first-time environment setup
- [DEVELOPMENT.md](DEVELOPMENT.md) — Workflow for adding apps, libraries, and BUILD.bazel targets
- [TESTING.md](TESTING.md) — Running tests with Bazel
- [CONFIGURATION.md](CONFIGURATION.md) — Build settings and .bazelrc configuration, including the shared `bazel vendor` directory that de-duplicates external-repo disk usage across worktrees
- [DEPENDENCIES.md](DEPENDENCIES.md) — Managing Python (uv) and Go (bzlmod) dependencies
- [DEPENDENCY_UPDATES.md](DEPENDENCY_UPDATES.md) — **Proposed.** Keeping deps current: Renovate + Bazel fixup workflow + `/deps` agent triage skill; inventory of every pin surface incl. bespoke ones
- [PYTHON_UPGRADE.md](PYTHON_UPGRADE.md) — Upgrading the Python version across the repo
- [GO_DEPENDENCIES.md](GO_DEPENDENCIES.md) — Adding Go dependencies with bzlmod

## Containers & Images

- [DOCKER.md](DOCKER.md) — **⚠️ Read before touching images.** OCI build system, cross-compilation, platform targets
- [IMAGE_LAYER_CACHING.md](IMAGE_LAYER_CACHING.md) — Container layer caching strategy with Bazel

## Release & CI/CD

- [RELEASE.md](RELEASE.md) — Release system: `release_app` macro, change detection, multi-arch publishing
- [RELEASE_HELPER_FAST_MODE.md](RELEASE_HELPER_FAST_MODE.md) — `release_helper`'s `--fast` flag: static Starlark-AST discovery as a drop-in replacement for `bazel query`/`cquery` app/chart discovery — read before touching `release_app`/`release_helm_chart` macro semantics or `tools/release_helper_go/cmd/discover_fast.go`
- [HELM.md](HELM.md) — Automatic Helm chart generation from app metadata
- [HELM_RELEASE.md](HELM_RELEASE.md) — Helm chart release integration with GitHub Actions
- [CI_CD.md](CI_CD.md) — GitHub Actions workflow overview, including the App Registry recording steps and `promote.yml`
- [BAZEL_CACHE_IMAGE.md](BAZEL_CACHE_IMAGE.md) — **POC, opt-in.** Devcontainer-built Docker image with a pre-warmed `bazel build //...` output_base, for cutting CI's cold-start cache/toolchain download cost
- [CLEANUP.md](CLEANUP.md) — Tag, release, and GHCR package cleanup tooling
- [../tools/app_registry/TOC.md](../tools/app_registry/TOC.md) — App Registry: gRPC service indexing published artifacts and tracking per-environment promotion state. Recording is wired into the release pipeline behind an opt-in flag (off by default); promotion and version allocation are built but not yet in real use — see its `OPERATIONS.md` for the day-2 runbook

## Libraries & Integrations

- [ALEMBIC_CONSOLIDATION.md](ALEMBIC_CONSOLIDATION.md) — Consolidated Alembic migration library (use `//libs/python/alembic`)
- [LOGGING_AUTO_DETECTION.md](LOGGING_AUTO_DETECTION.md) — How the logging library auto-detects OTLP vs console output
- [LOGGING_ENV_VARS.md](LOGGING_ENV_VARS.md) — Environment variables controlling logging behavior
- [STEAMCMD_INTEGRATION.md](STEAMCMD_INTEGRATION.md) — SteamCMD tool packaging

## Agent Skills

- [skills/architecture-scd2/SKILL.md](skills/architecture-scd2/SKILL.md) — Canonical, harness-neutral SCD2 (`valid_from`/`valid_to`) convention: write path, current-value/point-in-time query patterns, worked examples. Symlinked into `.claude/skills/architecture-scd2` for Claude Code; `AGENTS.md` § SCD2 keeps only the short, always-loaded naming/carve-out rules
- [skills/architecture-observability/SKILL.md](skills/architecture-observability/SKILL.md) — Canonical observability wiring: required `logging.Configure` flags, flush on exit, otelhttp/otelgrpc wrapping, per-tool-call MCP spans via `libs/go/mcpobs`, review checklist. Symlinked into `.claude/skills/architecture-observability`; `AGENTS.md` § Observability keeps only the short, always-loaded rule
- [skills/doc-splitting/SKILL.md](skills/doc-splitting/SKILL.md) — Full doc-splitting mechanics: file-type-specific guidance (planning docs, cross-referenced reference docs, code modules, persona docs) and worked examples. Symlinked into `.claude/skills/doc-splitting` for Claude Code; `AGENTS.md` § Size Limits & Splitting keeps only the short, always-loaded threshold and numbered rules
- [skills/design-htmx-ui/SKILL.md](skills/design-htmx-ui/SKILL.md) — Cross-app UI design rules for the htmx apps: process (subject → objects → archetype → plan → build → critique), sidebar-workspace vs. top-nav-console layouts, page anatomy, the "real page" quality floor, htmx interaction rules, confirmation ladder, copy. Symlinked into `.claude/skills/design-htmx-ui`; color semantics stay owned by `manmanv2/ui/DESIGN_SYSTEM.md`
  - [skills/design-htmx-ui/references/workspace-shell.md](skills/design-htmx-ui/references/workspace-shell.md) — Proposed sidebar workspace layout (daisyUI drawer + properties rail) reference markup
  - [skills/design-htmx-ui/references/app-exemplars.md](skills/design-htmx-ui/references/app-exemplars.md) — Per-app scorecard: patterns to copy (with file paths) and anti-patterns to avoid

## Implementation Plans & Feature Docs

- [INSTANCE_DRILLDOWN_IMPLEMENTATION.md](INSTANCE_DRILLDOWN_IMPLEMENTATION.md) — Game server instance drill-down page plan
- [PG_CONNECTION_POOLING_PLAN.md](PG_CONNECTION_POOLING_PLAN.md) — Postgres connection pool sizing/consolidation plan (issue #1022): current state across Go/Python, root cause, phased remediation

## Archive

Historical docs in [archive/](archive/) — preserved for context, not actively maintained.
