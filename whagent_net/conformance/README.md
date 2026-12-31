# whagent-net conformance

Deterministic coverage for the response-contract feature (M14 C45). The suite
loads `testdata/response_cases.json` and runs the same cases through the
shared contract resolver/validator, MCP caller adapters, editor components and
replay/event surfaces.

## Reproduce

From the repository root:

```
bazel test //whagent_net/conformance:response_contract_test --test_output=errors
```

Run the Tiltfile structural checks too:

```
bazel test //whagent_net/conformance:conformance_test --test_output=errors
```

Run the whole domain test set:

```
bazel test //whagent_net/...
```

Real-Postgres integration suites (require Docker) that back the persistence
and rendered-interaction criteria:

```
bazel test //whagent_net/session:session_integration_test --test_output=all
bazel test //whagent_net/api/handlers:session_integration_test --test_output=all
bazel test //whagent_net/ui:ui_integration_test --test_output=all
```

## What the target checks

- `response_matrix_test.go`: rule x surface coverage, full schema/candidate
  round trips, configuration bounds (depth 16/17, nodes 256/257, attempt limits
  0/1/10/11), constraint neighbors, duplicate/malformed JSON, and one-turn
  precedence.
- `response_callers_test.go`: identical override forwarding and typed outcome
  parity between `send_turn` (consumer), `start_session` (parent) and the
  service resolver, with invalid overrides rejected before any RPC.
- `response_editor_test.go`: rendered editor and composer components retain
  unsaved edits and inline errors, preview the effective mode/limit, and keep
  candidate content out of progress/failure rows.
- `response_replay_test.go`: accepted and exhausted outcomes replay identically
  without rerunning, progress attempt boundaries, and rejected-content canaries
  never appear in payloads or diagnostics.
