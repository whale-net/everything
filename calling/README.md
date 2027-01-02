# calling

Lets a whale-net agent talk to a person on the phone through Twilio
ConversationRelay, using a whagent-net session. Milestone M1 only lets an
operator ring consenting testers. Nothing places a call yet: this is the
groundwork (service, migrations, chart, local dev).

## Binaries

| Name | Kind | Description |
|------|------|-------------|
| `migrate` | job | Applies `migrate/schema/migrations` via `libs/go/migrate` |
| `server` | HTTP | `/health` plus the signed-in operator page, clean shutdown on SIGTERM |

## Local development

```bash
bazel build //calling/...
bazel test //calling/...
bazel run //calling/server                         # serves :8080
curl http://localhost:8080/health                  # ok
```

Migrations need Postgres and a Docker daemon:

```bash
bazel test //calling/migrate/schema:schema_integration_test --test_output=all
```

Tilt: `tilt up` from `calling/` starts Postgres, the migration job and the server.
Locally it defaults to `AUTH_MODE=none` (htmxauth's dev user) and the in-process
fake Twilio and whagent-net (`CALLING_FAKE_TWILIO=true`,
`CALLING_FAKE_WHAGENT=true`), so the operator page is at
http://localhost:8086/ with no Twilio account or Keycloak realm needed.

## Tester wording

Version v1. Any change to this text means a new version, and every tester
must agree again.

```text
We would like to ring you to test a phone call with an AI.
- You will talk to an AI, not a person. It can be wrong.
- Your words are turned into text and kept as a transcript in whagent-net. Only you can read it there, plus our calling service while test calls are running. The people who run our servers could also reach it. There is no end date: after about 7 days it moves to long-term storage and stays. We have no way to delete it for you today.
- Our calling service keeps the times of the call, how it ended, how long each reply took, what the call cost, and that you agreed. This has no end date either. It holds your latest words only while the call is running, and keeps no transcript and no phone number.
- Your number is kept in your whale-net account, where you can change or remove it. Twilio, the phone company we use, gets your number and hears the call. We do not ask it to record the call or keep a transcript. Its call log shows your number for about 13 months, and may keep it after that. You can ask us to delete those log entries.
- The AI company that writes the replies gets your words as text. Web searches may be sent to another company. We do not know how long either keeps them.
- Please do not say phone numbers, passwords or anything private. We try to hide phone numbers but may miss some.
- For one or more calls we may ask you to record the call on your own device, to time the replies. You can say no. Please delete it once the times are read.
- You can hang up at any time. To stop being called, tell the operator and you will be taken off the list at once. Telling the AI is not enough.
```
