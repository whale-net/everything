# friendly-computing-machine
slackbot

## Environment Setup
Use `uv` for dependency management:
```bash
uv venv
source .venv/bin/activate
uv sync
```
Optionally point your IDE at `./.venv/bin/python`.

Install the Temporal CLI from https://docs.temporal.io/cli if you plan to run the worker locally.

### Environment Variables
Copy `.env.example` into the project root as `.env` and fill in the values:
```bash
cp .env.example .env
```
Required settings:
```bash
SLACK_BOT_TOKEN=<BOT token from slack>
SLACK_APP_TOKEN=<APP token from slack>
POSTGRES_URL=postgresql+psycopg2://username:password@host:port/database
GOOGLE_API_KEY=https://aistudio.google.com/app/apikey
APP_ENV=dev
TEMPORAL_HOST=localhost:7233
```
Required to use the whagent-net `@mention` integration (see [docs/whagent_integration.md](docs/whagent_integration.md)):
```bash
WHAGENT_API_URL=<whagent-net api gRPC address, e.g. localhost:50054>
WHAGENT_UI_PUBLIC_URL=<whagent-net ui base URL, e.g. https://whagent.example.com>
WHAGENT_KEYCLOAK_TOKEN_URL=<Keycloak token endpoint>
WHAGENT_CLIENT_ID=<fcm's service-account client id>
WHAGENT_CLIENT_SECRET=<fcm's service-account client secret>
```
Required to run the OIDC identity-link web app (see [ARCHITECTURE.md](ARCHITECTURE.md) and [ENV.md](ENV.md)):
```bash
FCM_WEB_PUBLIC_URL=<externally-reachable base URL of the web app, e.g. http://localhost:8000>
FCM_OIDC_ISSUER_URL=<Keycloak realm issuer URL>
FCM_OIDC_CLIENT_ID=<confidential browser-login client id>
FCM_OIDC_CLIENT_SECRET=<confidential browser-login client secret>
FCM_WEB_SESSION_SECRET=<a long random signing key>
```
Load them before running the CLI:
```bash
export $(cat .env | xargs)
```

## Running Locally
Start a Temporal dev server:
```bash
temporal server start-dev
```

Run the Slack bot (Socket Mode):
```bash
uv run fcm bot run-slack-socket-app
```

Run the task pool (scheduled background tasks, e.g. the weekly music poll) in a second process:
```bash
uv run fcm bot run-taskpool
```

Run the Temporal worker:
```bash
uv run fcm workflow run
```

Run the OIDC identity-link web app (serves on `http://localhost:8000`, `/health` returns `ok`):
```bash
uv run fcm web run
```
Manual end-to-end check against a dev Keycloak: open
`http://localhost:8000/link/<token>` in a browser (mint a token with
`mint_link_token` from the DAL or a shell), complete the Keycloak login, and confirm the
`slackkeycloakidentity` row now holds your `(iss, sub)`. See
[ARCHITECTURE.md](ARCHITECTURE.md) for the full flow.

## Postgres tests
Most FCM tests use in-memory SQLite. Tests that need a real server (row locks, triggers, migrations) are tagged `fcm-postgres` and read `FCM_TEST_POSTGRES_URL`, a superuser URL of a throwaway Postgres server. Each test creates and drops its own database there. Without the variable they skip; with `FCM_TEST_POSTGRES_REQUIRED=1` they fail instead.

Run them against a local container:
```bash
docker run -d --rm --name fcm-pg -e POSTGRES_USER=dbtest -e POSTGRES_PASSWORD=dbtest \
  -e POSTGRES_DB=dbtest -p 5434:5432 postgres:16-alpine
export FCM_TEST_POSTGRES_URL='postgresql://dbtest:dbtest@localhost:5434/dbtest?sslmode=disable'
bazel test --test_env=FCM_TEST_POSTGRES_URL --test_env=FCM_TEST_POSTGRES_REQUIRED=1 \
  --test_tag_filters=fcm-postgres //friendly_computing_machine/tests/...
docker rm -f fcm-pg
```

## Slash commands
- `/wai <prompt>` — AI answer grounded in the channel's recent `/wai` exchanges (genaitext), not in Slack channel messages.
- `/wpoll` — opens a form to build a Simple Poll-style poll with vote buttons; `/wpoll "Question?" "Option 1" "Option 2" [anonymous] [limit N]` creates one inline. See [docs/poll.md](docs/poll.md).

## AI agent sessions
`@mention` the bot in a channel linked to a whagent-net agent to start a threaded AI session. See [docs/whagent_integration.md](docs/whagent_integration.md).

The `fcm-queue-helper` agent lets friends ask which game queues they could join from whagent-net's web page. Its setup and operation runbook is [docs/queue_agent.md](docs/queue_agent.md).

## Logging, Tracing, and Metrics
Logging uses the standard library with optional OTLP export. Tracing is enabled with `--log-tracing` (bot, taskpool, worker, and web pass it): `libs/python/logging` installs the OTLP tracer provider and W3C propagator, Slack handlers open spans, Temporal's `TracingInterceptor` carries context into workflows and activities, and the whagent-net gRPC client injects `traceparent` so whagent-net spans join the same trace. Auto-instrumentation for logging proved unreliable, so logging remains manual. Metrics are currently out of scope. An OTEL collector should ingest signals according to the Helm values. Python keeps logging to stdout, though you can disable it if needed.

## Additional Notes
To bootstrap Opentelemetry auto-instrumentation outside Tilt:
```bash
uv run opentelemetry-bootstrap -a requirements | uv pip install --requirement -
```

Reference commit for the final task-pool-heavy version: https://github.com/whale-net/friendly-computing-machine/releases/tag/taskpool-last-stop