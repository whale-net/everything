# whagent-net — TOC

Temporal-backed AI agent framework: session service, transcript store,
Temporal session workflows, MCP surface, and an embeddable session UI.

## Start Here

- [`README.md`](README.md) — What this domain is, current status (M1
  shipped), the four binaries, the Keycloak role M1's seeded agent
  requires, the agent-definition config (`config/agents.yaml`), and local
  dev (`bazel run` targets + Tilt).
- [`ARCHITECTURE.md`](ARCHITECTURE.md) — Component map, the
  session/transcript/context split, transcript storage tiers (RMQ bus /
  Postgres hot / S3 cold), service-vs-package boundary, session workflow,
  tool contract for domain-owned MCP servers, embeddable UI model, auth
  chaining, idempotency, phasing, open items. Read before scoping or
  designing any whagent-net work.
- [`ENV.md`](ENV.md) — Environment variables for all four M1 binaries
  (`migrate`, `api`, `worker`, `mcp`).
- [`docs/INTEGRATING.md`](docs/INTEGRATING.md) — The two-layer
  authorization model (`required_role` on the caller vs. per-user checks
  in the domain MCP) and checklists for adding a domain MCP server or a
  delegating client like fcm. Read before wiring any new integration.
- [`conformance/README.md`](conformance/README.md) — Response-contract
  conformance fixture and reproducible Bazel test commands.

## Product Docs

- [`PRODUCT.md`](PRODUCT.md) — Product brief: vision, personas, load-bearing
  decisions (LB1–LB7), non-goals, and a jump table to the current state,
  capability map (C1–C26), and milestone roadmap (M1–M3). Read before scoping
  or designing any whagent-net work; amended only via `/project-manager:product`.

## Proposals

- [`OMNIGENT_RUNTHROUGH_WORKFLOW_POC.md`](OMNIGENT_RUNTHROUGH_WORKFLOW_POC.md)
  — discussion draft, not yet scoped: a short-lived Temporal workflow
  representing one linear "run-through" of a plan/implement/validate loop
  (like `krill-work:loop-plan-implement-validate`) over Omnigent-backed agent
  sessions, contrasted with `SessionWorkflow`'s long-lived signal-per-turn
  shape. Loop/retry judgment stays with the calling agent; Temporal only owns
  the mechanical phase sequencing.

## Related

- GitHub issue #1552 — the original manmanv2-scoped exploration this domain
  generalizes.
- [`audience_score_system/TOC.md`](../audience_score_system/TOC.md) —
  first consumer: existing Go MCP server (M1 tool target) and the M3
  embedded research-agent host.
- [`manmanv2/TOC.md`](../manmanv2/TOC.md) — second tool target: the
  `manmanv2-ops` agent against manmanv2's MCP server.
- [`friendly_computing_machine/docs/whagent_integration.md`](../friendly_computing_machine/docs/whagent_integration.md)
  — fcm's Slack bot, the first delegating (`on_behalf_of`) client.
