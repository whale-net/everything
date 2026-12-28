# leaflab-device-api

Device-facing HTTPS JSON service. Boards call it directly; it never serves operators.

- `POST /v1/enrol` `{device_id, code, credential}` — enrol a board with a one-time code. Allowed when the device has no board, no open owner, or the open owner is the code's issuer; otherwise only a re-pair code issued by the current owner for that board succeeds. The server stores only a hash of `credential`. A board that missed the reply may repeat the same request: the used code is accepted while the board holds the credential that enrolment stored and the issuer still owns it; nothing is written.
- `POST /v1/token` `{device_id, credential}` — exchange the current credential for a 24h broker login. When a dev firmware offer is queued the response carries `offer {build, sha256, size, url, url_expires_at}`; the `url` is a 15 minute presigned download URL (never logged); with nothing queued the field is absent.
- `GET /.well-known/jwks.json`, `GET /healthz`

Wire shapes live in `wire.go`; a newer server only adds optional fields. Secrets (credentials, codes) are never logged or put on spans.

Build: `bazel build //leaflab/deviceapi`. Env: [ENV.md](ENV.md).
