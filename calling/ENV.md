# calling — Environment Variables

## server

The server mounts the signed-in operator page and Twilio callbacks beside
`/health`. Session state lives in Postgres (`ui_sessions`, migration 001) via
`libs/go/htmxauth`'s database-backed sessions, so both replicas see the same
sign-in and roles. Every operator-page route and action requires the realm
role named by `CALLING_OPERATOR_ROLE`; a session with missing roles is refused.

### Server and database

| Variable | Default | Description |
|----------|---------|-------------|
| `CALLING_SERVER_ADDR` | `:8080` | Address the HTTP server listens on |
| `PG_DATABASE_URL` | *(required)* | Postgres connection string; also backs `ui_sessions` for htmxauth's database-backed sessions |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | *(injected by Helm)* | OTLP collector for logs and traces |

### Sign-in and roles

| Variable | Default | Description |
|----------|---------|-------------|
| `AUTH_MODE` | `none` | `none` (local dev synthetic htmxauth user carrying all roles) or `oidc` (Keycloak sign-in; requires the `CALLING_OIDC_*` variables) |
| `SECRET_KEY` | `dev-secret-key-change-in-production` | Set a deployment secret (**secret**) shared across replicas to encrypt htmxauth's database-backed session tokens |
| `CALLING_OIDC_ISSUER` | `""` | Keycloak realm issuer; required with `AUTH_MODE=oidc`, and also the issuer stamped on every calling identity. Local Tilt sets `dev-issuer` |
| `CALLING_OIDC_CLIENT_ID` | `""` | Set to `calling-web` with `AUTH_MODE=oidc`; not a service account |
| `CALLING_OIDC_CLIENT_SECRET` | `""` | Applied `calling-web` client secret (**secret**), required with `AUTH_MODE=oidc` |
| `CALLING_OIDC_REDIRECT_URI` | `http://localhost:8086/auth/callback` | Exact public operator-page URI ending in `/auth/callback`, registered on `calling-web` |
| `CALLING_OPERATOR_ROLE` | `calling-operator` | Realm role required on every operator page route and action; missing roles fail closed with 403 |

For deployed operator sign-in, set `AUTH_MODE=oidc`. Use the applied
Keycloak realm issuer as `CALLING_OIDC_ISSUER` (`https://<host>[/<prefix>]/realms/<realm>`).
`calling-web` must include realm roles in the ID token so calling can check
`CALLING_OPERATOR_ROLE` (`calling-operator`). Do not map the tester number
into any token or user-info response.

### Tester number lookup (Keycloak Admin API)

| Variable | Default | Description |
|----------|---------|-------------|
| `CALLING_KEYCLOAK_NUMBER_ATTRIBUTE` | `calling_phone_number` | Keycloak user attribute to read by user ID immediately before dialling |

For a real lookup, leave `CALLING_FAKE_WHAGENT=false` and set
`CALLING_OIDC_ISSUER`, `CALLING_WHAGENT_CLIENT_ID` (`calling-dev` in dev,
`calling-prod` in prod), and `CALLING_WHAGENT_CLIENT_SECRET` (the applied
secret for that service account, not `calling-web`). The applied profile
key is `calling_phone_number`; no override or separate admin secret is needed.
The service accounts have `realm-management` → `view-users` for admin reads;
do not grant `manage-users`.

Calling requests a client-credentials token at
`<issuer>/protocol/openid-connect/token` and reads exactly one user at
`<host>[/<prefix>]/admin/realms/<realm>/users/<user-id>`. It reads the configured
key in `attributes` at dial time and keeps no copy. The admin lookup derives
its URLs from the issuer; `CALLING_WHAGENT_TOKEN_URL` is only for whagent-net.
Keep admin event representations disabled so the number is not recorded there.

### Twilio, dialing and endings

| Variable | Default | Description |
|----------|---------|-------------|
| `CALLING_FAKE_TWILIO` | `false` | Local dev only: run calling's in-process fake Twilio REST server instead of a real account. Tilt enables this by default |
| `CALLING_TWILIO_BASE_URL` | `https://api.twilio.com` | Twilio REST base URL (ignored when `CALLING_FAKE_TWILIO=true`) |
| `CALLING_TWILIO_ACCOUNT_SID` | `""` | Twilio account SID; fake mode defaults it to `AC-fake` |
| `CALLING_TWILIO_AUTH_TOKEN` | `""` | Twilio auth token (**secret**); also verifies Twilio callback signatures; fake mode defaults it to `fake-token` |
| `CALLING_AGENT_ID` | `""` | whagent-net agent id used for test sessions (dialing refuses when unset) |
| `CALLING_FROM_NUMBER` | `""` | Twilio number calls are placed from (dialing refuses when unset) |
| `CALLING_CALLBACK_BASE_URL` | `""` | Public base URL Twilio uses for callbacks and signed addresses |
| `CALLING_TWIML_URL` | `""` | Public URL for calling's signed `/twiml` endpoint; it returns the ConversationRelay address under `CALLING_CALLBACK_BASE_URL` |
| `CALLING_RING_SECONDS` | `30` | Ring timeout sent on each dial |
| `CALLING_MAX_SECONDS` | `600` | Maximum call length sent on each dial |
| `CALLING_DAILY_MAX_CALLS` | `0` | Daily call limit; `0` refuses every start with "daily limits not set" |
| `CALLING_DAILY_MAX_RESERVED_SECONDS` | `0` | Daily reserved-second limit; `0` refuses every start with "daily limits not set" |

### whagent-net sessions and local fakes

| Variable | Default | Description |
|----------|---------|-------------|
| `CALLING_FAKE_WHAGENT` | `false` | Local dev only: run calling's in-process fake whagent-net session service and fake tester-number source. Tilt enables this by default |
| `CALLING_FAKE_TESTER_NUMBER` | `+15550001234` | Tester phone number served by the fake number source when `CALLING_FAKE_WHAGENT=true` |
| `CALLING_WHAGENT_ADDR` | `""` | whagent-net gRPC address (unused when `CALLING_FAKE_WHAGENT=true`) |
| `CALLING_WHAGENT_AUTH_MODE` | `none` | `none` or `oidc` for calling's service-account connection to whagent-net |
| `CALLING_WHAGENT_TOKEN_URL` | `""` | OIDC token URL for client-credentials auth when `CALLING_WHAGENT_AUTH_MODE=oidc` |
| `CALLING_WHAGENT_CLIENT_ID` | `""` | Applied service-account client id for whagent-net and Keycloak Admin API (`calling-dev` or `calling-prod`) |
| `CALLING_WHAGENT_CLIENT_SECRET` | `""` | Applied secret (**secret**) for that service account; used by whagent-net and the Keycloak Admin API lookup |

## migrate

| Variable | Default | Description |
|----------|---------|-------------|
| `PG_DATABASE_URL` | *(required unless `DB_*` is set)* | Postgres connection string |
| `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `DB_SSL_MODE` | `localhost`, `5432`, `postgres`, `""`, `postgres`, `disable` | Used only when `PG_DATABASE_URL` is unset |
| `MIGRATE_AUTO_DOWN` | `false` | Allow an automatic rollback when the DB is ahead of this image. See `libs/go/migrate/README.md` |
| `MIGRATE_BYPASS_VERSION` | off | Ceiling for an additive-only DB-ahead state. See `libs/go/migrate/README.md` |
