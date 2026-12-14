# leaflab-emulator — Environment Variables

> Read this when configuring, deploying, or debugging the board emulator.

## Broker and enrolment

Each simulated board enrols itself (`POST /v1/enrol` with a one-time code from
leaflab-api), exchanges its own credential for a 24h broker JWT
(`POST /v1/token`), and connects to MQTT with it. The JWT is renewed 10 minutes
before expiry (the board reconnects with the new login). There is no shared
broker user.

| Variable | Default | Required | Description |
|----------|---------|----------|-------------|
| `MQTT_BROKER_URL` | `tcp://localhost:1883` | No | Broker address, e.g. `tcp://leaflab-rabbitmq.leaflab-local-dev.svc.cluster.local:1883` |
| `DEVICE_API_URL` | `http://localhost:8081` | No | leaflab-device-api base URL (enrol, token) |
| `LEAFLAB_API_URL` | `localhost:50051` | No | leaflab-api gRPC address; the emulator calls `CreateEnrolmentCode` as the local `dev-user`, which must have a `leaflab_user` row (Tilt seeds it) |

## Emulation

| Variable | Default | Required | Description |
|----------|---------|----------|-------------|
| `SCENARIO_DIR` | `leaflab/scripts/scenarios` | No | Directory holding scenario JSON |
| `EMULATOR_BOARDS` | `""` | No | `<scenario>[:<count>][@<device_id>]`, comma-separated. Empty means one board per scenario file in `SCENARIO_DIR`. See [`README.md`](README.md#selecting-boards--emulator_boards) for the full grammar. |
| `PUBLISH_INTERVAL` | `5s` | No | `time.Duration` string (e.g. `5s`, `500ms`) — default reading-publish interval |
| `RANDOM_SEED` | `0` | No | `int64`; `0` means seed from current time |

`PUBLISH_INTERVAL` and `RANDOM_SEED` fail fast at startup if set to a value that cannot be parsed, rather than silently falling back to their defaults.

## Logging

Standard `libs/go/logging` environment auto-detection also applies
(`APP_NAME`, `APP_DOMAIN`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_*_DISABLED`,
etc.) — see that package's doc comment for the full list. `main.go` sets
`ServiceName`/`Domain` explicitly (`leaflab-emulator`/`leaflab`), so the
`APP_NAME`/`APP_DOMAIN` env vars are not needed under Tilt; the rest still
apply.

## Local Development (Tilt)

All values are injected from the Tiltfile. No `.env` file is needed.

```bash
MQTT_BROKER_URL=tcp://leaflab-rabbitmq.leaflab-local-dev.svc.cluster.local:1883
DEVICE_API_URL=http://leaflab-device-api.leaflab-local-dev.svc.cluster.local:8080
LEAFLAB_API_URL=leaflab-api.leaflab-local-dev.svc.cluster.local:50051
```
