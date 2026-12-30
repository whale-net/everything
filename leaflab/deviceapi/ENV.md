# leaflab-device-api — Environment Variables

> Read this when configuring, deploying, or debugging `leaflab-device-api`.

| Variable | Default | Description |
|----------|---------|-------------|
| `HOST` | `0.0.0.0` | HTTP listen address |
| `PORT` | `8080` | HTTP listen port |
| `PG_DATABASE_URL` | `""` | PostgreSQL connection string (leaflab database) |
| `OPENBAO_ADDR` | `""` | OpenBao address. When set, broker JWTs are signed by transit key `OPENBAO_TRANSIT_KEY` (ES256, JWS marshaling); when unset, an in-process dev signer is used (Tilt/local; keys regenerate on restart, so tokens from before a restart fail verification) |
| `OPENBAO_TOKEN` | `""` | Static OpenBao token allowed to sign and read the transit key. Ignored when `OPENBAO_K8S_ROLE` is set |
| `OPENBAO_K8S_ROLE` | `""` | OpenBao Kubernetes-auth role. When set, the service logs in with its pod ServiceAccount token and re-logs in as the lease runs out (use this in a cluster) |
| `OPENBAO_K8S_MOUNT` | `kubernetes` | Kubernetes auth mount path |
| `OPENBAO_K8S_TOKEN_PATH` | `/var/run/secrets/kubernetes.io/serviceaccount/token` | ServiceAccount token file |
| `OPENBAO_TRANSIT_MOUNT` | `transit` | Transit mount path |
| `OPENBAO_TRANSIT_KEY` | `leaflab-mqtt-jwt` | Transit key name. Retain old key versions at least 24h (`min_available_version`) so JWKS keeps serving them after rotation |
| `TOKEN_ISSUER` | `leaflab-device-api` | JWT `iss` |
| `MQTT_RESOURCE_SERVER_ID` | `rabbitmq` | JWT `aud` and scope prefix (RabbitMQ `resource_server_id`) |
| `MQTT_VHOST` | `*` | Vhost segment in JWT scopes |
| `MQTT_LOGIN_VHOST` | `""` | Vhost boards connect to. When set, the returned username is `<vhost>:<device id>`; when unset, boards land in the broker's default MQTT vhost. Must match the vhost the processor consumes from |
| `MQTT_BROKER_HOST` | `""` | MQTT broker host advertised as `mqtt_host` in `POST /v1/token`. When empty, all three broker endpoint fields are omitted from the response |
| `MQTT_BROKER_PORT` | `8883` | MQTT broker port advertised as `mqtt_port`; validated to 1..65535 at startup. Takes effect only when `MQTT_BROKER_HOST` is set |
| `MQTT_BROKER_TLS` | `true` | MQTT broker TLS flag advertised as `mqtt_tls`; must parse as a boolean at startup. Takes effect only when `MQTT_BROKER_HOST` is set |
| `FIRMWARE_S3_BUCKET` | `""` | Bucket holding firmware images. When set, offer locations are object keys presigned (15 min GET) for boards; when unset, locations pass through unchanged (local dev) |
| `FIRMWARE_S3_REGION` | `us-east-1` | S3 region |
| `FIRMWARE_S3_ENDPOINT` | `""` | Internal S3 endpoint (MinIO/OVH) |
| `FIRMWARE_S3_PUBLIC_ENDPOINT` | `""` | Board-reachable endpoint used for presigned URLs |
| `FIRMWARE_S3_PUBLIC_PATH_STYLE` | `false` | `true` for path-style presigned URLs (MinIO) |
| `FIRMWARE_S3_ACCESS_KEY` / `FIRMWARE_S3_SECRET_KEY` | `""` | Static credentials (MinIO); else default AWS chain |

Logging/tracing export uses the shared `libs/go/logging` OTLP variables.
