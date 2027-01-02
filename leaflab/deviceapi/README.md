# leaflab-device-api

Device-facing HTTPS JSON service. Boards call it directly; it never serves operators.

- `POST /v1/enrol` `{device_id, code, credential}` — enrol a board with a one-time code. Allowed when the device has no board, no open owner, or the open owner is the code's issuer; otherwise only a re-pair code issued by the current owner for that board succeeds. The server stores only a hash of `credential`. A board that missed the reply may repeat the same request: the used code is accepted while the board holds the credential that enrolment stored and the issuer still owns it; nothing is written.
- `POST /v1/credential/replace` `{device_id, credential, new_credential}` — register a replacement for the current credential (204; 401 `credential refused` otherwise; 400 if the two are equal). Only a hash is stored; one is pending at a time and a newer one overwrites it. The current credential keeps working until the replacement is first used at `/v1/token`; re-enrolment discards a pending one.
- `POST /v1/token` `{device_id, credential}` — exchange the current credential (or the pending replacement, which this promotes, refusing the old one from then on) for a 24h broker login. When a dev firmware offer is queued or a release is approved the response carries `offer {build, sha256, size, url, url_expires_at}`; the `url` is a 15 minute presigned download URL (never logged); with neither the field is absent. When `MQTT_BROKER_HOST` is configured the response also carries the broker endpoint `mqtt_host`, `mqtt_port`, `mqtt_tls`, so a board needs no provisioned broker settings; otherwise all three are absent. See "Which offer" below.
- `GET /.well-known/jwks.json`, `GET /healthz`

`device_id` is 1-31 characters of `A-Z a-z 0-9 _ -`; any other value is `400 invalid request` on all three `POST` routes.

## Which offer

Publishing a release offers nothing. An approved release is offered while its approval is pending, it is not withdrawn, the approver still owns the board, and the release is promoted to this environment or the board's latest report has dev updates on (`leaflab/ARCHITECTURE.md`, "Promotion gate"); `sha256` and `size` describe the payload, `url` serves the whole signed image.

Approving supersedes the board's open dev offer. A dev offer queued after the approval wins over it, unless the board's latest report says dev updates are off.

The approval becomes installed when the board reports running the approved build (`leaflab-processor`).

Wire shapes live in `wire.go`; a newer server only adds optional fields. Secrets (credentials, codes) are never logged or put on spans.

Build: `bazel build //leaflab/deviceapi`. Env: [ENV.md](ENV.md).
