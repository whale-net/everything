# whagent-net response-contract conformance

Deterministic coverage for the response-contract feature (M14 C45). The
shared fixture `testdata/response_cases.json` drives the candidate/override
matrix and the real engine conformance tests, and its `rule_coverage` manifest
links every approved rule x surface to executable test functions that the
matrix test resolves against the real source files.

## Reproduce

From the repository root, the umbrella hermetic conformance gate:

```
bazel test //whagent_net/conformance:response_contract_test --test_output=errors
```

That test suite aggregates:

- `//whagent_net/conformance:response_matrix_test` - shared schema/candidate
  and one-turn precedence matrix, rule-by-surface executable linkage,
  real MCP tool argument validation/forwarding, rendered component checks,
  replay payloads and canary redaction.
- `//whagent_net/worker:worker_test` - real turn engine (`enforceResponseContract`
  correction loop, scripted provider/tool counters, deterministic clock,
  first/last success, exhaustion, cancellation/provider/cumulative caps,
  tool-side-effect safety, workflow override exhaustion then inheritance).
- `//whagent_net/api/handlers:handlers_test` - real `SessionServer` handlers
  over a real in-memory gRPC server with real MCP consumer/parent tools,
  pinned revision resolution, invalid-before-mutation, typed reconnect
  recovery, structured failure and canary withholding.
- `//whagent_net/ui:ui_test` - real editor/composer HTTP handlers and
  rendered templ with unsaved-edit retention through failed format/check/
  save, preview/send reset to inheritance and pinned revision/progress
  rendering.
- `//whagent_net/responsecontract:responsecontract_test` and
  `//whagent_net/mcp/tools:tools_test` - contract and MCP tool layers.

Run the Tiltfile structural checks too:

```
bazel test //whagent_net/conformance:conformance_test --test_output=errors
```

Run the whole domain test set:

```
bazel test //whagent_net/...
```

Real-Postgres integration suites (require Docker) that back persistence,
real workflow/activity execution and real gRPC/MCP caller parity:

```
bazel test //whagent_net/worker:worker_integration_test --test_output=all \
  --test_filter='TestResponseContractConformanceIntegration_.*'

bazel test //whagent_net/api/handlers:session_integration_test --test_output=all \
  --test_filter='TestResponseContractConformanceIntegration_.*'

bazel test //whagent_net/session:session_integration_test --test_output=all \
  --test_filter='TestResponseSettingsStore_.*|TestStore_.*ResponseOutcome.*'

bazel test //whagent_net/ui:ui_integration_test --test_output=all
```

## What the target checks

- `response_matrix_test.go`: candidate round trips, constraint neighbors,
  configuration bounds (depth 16/17, nodes 256/257, limits 0/1/10/11),
  one-turn precedence, pinned schema/limit round trip, and rejection of
  duplicate/malformed/prose/fenced/trailing/non-JSON candidates with the
  fixture's real canary used as input and asserted absent from diagnostics.
- `response_coverage_test.go`: every rule x approved surface names at least
  one executable Go test function that actually exists in the real
  conformance source files; missing/renamed/stale links fail the suite.
- `response_callers_test.go`: real MCP tool parsing/validation and exact
  override forwarding through consumer `send_turn` and parent `start_session`
  without canned outcomes; invalid overrides rejected before any RPC.
- `response_editor_test.go`: rendered editor/composer components retain
  unsaved edits and inline errors, preview effective mode/limit, and keep
  candidate content out of progress/failure rows.
- `response_replay_test.go`: accepted and exhausted outcomes replay
  identically without rerunning, progress attempt boundaries, and the real
  canary is absent from history/stream/diagnostic surfaces.
- `worker/response_engine_conformance_test.go`: real engine loop driven by
  fixture `engine_cases`, scripted provider calls/tool counters and a
  deterministic clock; first/middle/last success, exhaustion at 1/3/10,
  correction tool-call rejection, cancellation, deterministic deadline,
  provider fault classification, cumulative cost cap, workflow tool-side-
  effect safety, override exhaustion then inherited success, and canary
  absence from outcomes and captured logs.
- `api/handlers/response_conformance_test.go`: real service handlers over
  real gRPC with real MCP tools for pinning, override selection, invalid
  rejection before mutation, caller parity, reconnect equality and canary
  withholding.
- `ui/response_conformance_test.go`: real editor/composer/session-detail
  handlers with templ rendering for add/change/clear/format/check/sample,
  failed-handler retention, preview/send reset, pinned revision display,
  distinct progress vs final answer, and canary-free rendering.
- Integration suites above exercise the real Postgres store, real
  `SessionWorkflow` + `Activities.CallModel` + real HTTP provider script,
  real progress/outcome reconnect reads without rerunning, and real
  gRPC + MCP service/consumer/parent parity.
