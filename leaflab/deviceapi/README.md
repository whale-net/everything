# leaflab-device-api

Device-facing HTTPS JSON service. Boards call it directly; it never serves operators.

- `POST /v1/enrol` `{device_id, code, credential}` — enrol a board with a one-time code. Allowed when the device has no board, no open owner, or the open owner is the code's issuer; otherwise only a re-pair code issued by the current owner for that board succeeds. The server stores only a hash of `credential`.
- `GET /healthz`

Wire shapes live in `wire.go`; a newer server only adds optional fields. Secrets (credentials, codes) are never logged or put on spans.

Build: `bazel build //leaflab/deviceapi`. Env: [ENV.md](ENV.md).
