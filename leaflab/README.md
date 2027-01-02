# LeafLab

Plant and environment monitoring firmware and data pipeline.

LeafLab devices read sensors (light, temperature, soil moisture, etc.), publish readings to MQTT, and feed a cloud processing pipeline. Each device is a small ESP32 board running firmware built in this monorepo.

---

## Projects

| Directory | Description |
|-----------|-------------|
| `sensorboard/` | ESP32 firmware that reads sensors via I2C and publishes via MQTT |
| `processor/` | Go service that consumes MQTT messages from RabbitMQ and writes to the database |
| `migrate/` | Database migration runner (TimescaleDB) |
| `mcp/` | Stateless MCP server (`leaflab-mcp`) for agent queries and board configuration over HTTPS — see [`mcp/README.md`](mcp/README.md) |

---

## Quick Start

```bash
# Build sensorboard firmware
bazel build //leaflab/sensorboard:sensorboard --config=esp32

# Flash to a connected ESP32 over USB
bazel run //leaflab/sensorboard:flash -- /dev/ttyUSB0

# Monitor serial output
bazel run //leaflab/sensorboard:serial

# Provision Wi-Fi + enrolment code (first time)
# --api-host and mqtt_host/mqtt_port/mqtt_tls are optional overrides; prod builds
# default to prod endpoints when omitted.
bazel run //leaflab/sensorboard:provision -- /dev/ttyUSB0 \
  --wifi-ssid MySSID --wifi-pass MyPass --enrol-code ABC123
```

See [`sensorboard/README.md`](sensorboard/README.md) for full build, flash, and extension instructions.

---

## Planted-secrets check

Proves device secrets (credentials, enrolment/re-pair codes, broker JWTs, firmware download URLs) never reach server or emulator logs or trace spans, and that `device_credential` holds only hashes:

```bash
leaflab/scripts/planted-secrets-check.sh   # needs Docker
```

It runs `TestPlantedSecretsNeverLeak` in `//leaflab/deviceapi:deviceapi_integration_test` (real HTTP + TimescaleDB container, otelhttp/otelpgx spans; enrol, re-pair, token, offers, refusals, DB errors), `//leaflab/api:api_test` (gRPC code issuance and offer queuing with otelgrpc and the logging interceptor) and `//leaflab/emulator:emulator_test` (enrol/login failures). Each plants known secrets, then searches captured logs and spans (`//leaflab/secretscheck`); any hit fails. The processor never handles device secrets, so it is not part of the check.

---

## Architecture Overview

```
Physical sensor (BH1750, etc.)
    ↓ I2C
ESP32 (leaflab/sensorboard firmware)
    ↓ MQTT over Wi-Fi
RabbitMQ (MQTT plugin, amq.topic exchange)
    ↓ AMQP
leaflab/processor (Go)
    ↓
TimescaleDB (PostgreSQL + timescaledb extension)
    ↓
Dashboards / analytics
```

The sensor firmware layer is fully unit-tested on the host — no hardware required for most development work. See [`ARCHITECTURE.md`](ARCHITECTURE.md) for the full design.

---

## Database Schema

```mermaid
erDiagram
    Board {
        bigserial board_id PK
        varchar device_id UK "eFuse MAC e.g. leaflab-ccdba79f5fac"
        timestamp registered_at
        timestamp last_seen_at
    }

    SensorType {
        bigserial sensor_type_id PK
        varchar name UK "illuminance | temperature | humidity"
        varchar default_unit "lx | degC | pct"
    }

    Sensor {
        bigserial sensor_id PK
        bigint board_id FK
        bigint sensor_type_id FK
        bigint region_id FK "nullable — current region"
        varchar name "current logical name"
        varchar unit
        int i2c_address "nullable"
        jsonb mux_path "[] = direct; [{muxAddress,muxChannel},...] outer→inner"
        timestamp registered_at
        timestamp last_seen_at
    }

    SensorNameHistory {
        bigserial sensor_name_history_id PK
        bigint sensor_id FK
        varchar name
        timestamptz valid_from
        timestamptz valid_to "null if current"
    }

    SensorHWHistory {
        bigserial history_id PK
        bigint sensor_id FK
        jsonb mux_path
        timestamptz valid_from
        timestamptz valid_to "null if current"
    }

    Region {
        bigserial region_id PK
        bigint parent_region_id FK "nullable"
        varchar name
        text description
        timestamp created_at
    }

    SensorRegionHistory {
        bigserial history_id PK
        bigint sensor_id FK
        bigint region_id FK
        timestamptz valid_from
        timestamptz valid_to "null if current"
    }

    DeviceConfig {
        bigserial config_id PK
        bigint board_id FK
        bigint version
        jsonb config_json "protojson DeviceConfig"
        boolean accepted
        timestamp pushed_at
        timestamp acked_at
    }

    SensorReading {
        bigserial reading_id PK
        bigint sensor_id FK
        bigint region_id FK "snapshot at insert"
        bigint config_version "nullable — active config version at insert"
        double value
        boolean valid
        int uptime_s
        timestamp recorded_at "hypertable partition key"
    }

    Board ||--o{ Sensor : "hosts"
    SensorType ||--o{ Sensor : "types"
    Region |o--o{ Sensor : "currently at"
    Region |o--o{ Region : "parent of"
    Sensor ||--o{ SensorNameHistory : "name history"
    Sensor ||--o{ SensorHWHistory : "hw address history"
    Sensor ||--o{ SensorRegionHistory : "region history"
    Region ||--o{ SensorRegionHistory : "recorded in"
    Sensor ||--o{ SensorReading : "produces"
    Board ||--o{ DeviceConfig : "configs"
```

Key design decisions:
- `sensor` is a stable dimension anchor — rename via config closes the old `sensor_name_history` row, opens new; `sensor_id` and reading history are unchanged
- `sensor.region_id` is a current-value cache; `sensor_region_history` records every assignment (SCD-2, `valid_from`/`valid_to`). Both are written only by `leaflab-api`'s `PlaceSensor` RPC — the device-config ack path never writes placement
- `sensor_reading.region_id` is snapshotted at insert so historical location is preserved when sensors move
- `sensor_reading.config_version` records which `DeviceConfig` was active at write time
- `sensor.mux_path` is JSONB supporting arbitrary mux cascade depth
- `device_config.config_json` stores protojson for human-readable SQL queries; device NVS uses binary nanopb
- Seven `v_` views expose all join logic for Grafana panels — see [DATA.md](DATA.md#analytical-views)

---

## Onboarding and configuring a board through the API

Every board, sensor and location configuration action in the web UI is also an
RPC that takes an API token. The examples are for Tilt
(`localhost:50051`, plaintext). Create the token in the UI on `/tokens` with
**Allow changes** ticked; a read-only token can only run the reads. The token
acts as you: board and sensor calls work only on boards you own, admin or not.
Releasing, reassigning or clearing a board's owner and firmware import,
withdrawal and approval stay out of the API for tokens.

```bash
export LEAFLAB_API_TOKEN=...   # never commit it
api() { grpcurl -plaintext -rpc-header "authorization: Bearer $LEAFLAB_API_TOKEN" \
  -d "${2:-{\}}" localhost:50051 "leaflab.api.v1.LeafLabAPI/$1"; }

# 1. Enrolment code (shown once, 15 minutes). Keep codeId to follow it.
api CreateEnrolmentCode
# 2. Write it to the board over USB (the one step outside the API).
bazel run //leaflab/sensorboard:provision -- /dev/ttyUSB0 \
  --wifi-ssid MySSID --wifi-pass MyPass --enrol-code XXXXX-XXXXX
# 3. UNUSED, EXPIRED, LOCKED_OUT, or USED with the board and whether it reports.
api GetEnrolmentCodeStatus '{"code_id": 1}'

# Read back: your boards (with online), sensors and wiring, addable chips, locations.
api ListBoardsWithState
api GetBoardDetail '{"board_id": 1}'
api ListSensors                                 # state and last heard, every board you own
api ListChipTypes
api GetRegionTree

# Configure. Add and rewire return a change id.
api AddSensorChip '{"board_id": 1, "chip_type": "CHIP_TYPE_SHT3X", "i2c_address": 68,
  "sensors": [{"sensor_type": "SENSOR_TYPE_TEMPERATURE", "name": "air"}]}'
api RewireChip '{"sensor_id": 2, "i2c_address": 69, "mux": {"mux_address": 112, "mux_channel": 1}}'
api GetSensorChange '{"change_id": 1}'    # submitted time, status, rejection reason
api ListSensorChanges '{"board_id": 1}'
api RenameBoard '{"board_id": 1, "name": "greenhouse"}'
api RenameSensor '{"sensor_id": 2, "name": "soil-air"}'
api RetireSensor '{"sensor_id": 2}'     # board stops reading it; history is kept
api CreateRegion '{"name": "shed"}'       # also RenameRegion, ReparentRegion
api SetBoardRegion '{"board_id": 1, "region_id": 3}'
api PlaceSensor '{"sensor_id": 2, "region_id": 3}'
api CreateRepairCode '{"board_id": 1}'    # re-pair a board you own
```

Enrolment needs `leaflab-device-api` deployed where the board connects; a code
stays `UNUSED` until the board enrols through it.

---

## Local Dev: Board Ownership Under Auth (M2)

Physical hardware is optional for most local work: `tilt up` also starts
`leaflab-emulator`, which publishes simulated board MQTT traffic against
real scenario configs so the rest of the pipeline (claiming, config push,
readings) can be exercised end to end without a flashed board — see
[`emulator/README.md`](emulator/README.md).

Under Tilt, `leaflab-api` and `leaflab-ui` both run with `GRPC_AUTH_MODE=none`
(no OIDC config), so every request is treated as a signed-in caller with
subject `dev-user`. `leaflab-mcp` runs with `GRPC_AUTH_MODE=oidc` and forwards
the verified whagent-net claim credential, so claim callers resolve as the
claim's subject instead of `dev-user`. The Tilt `leaflab-dev-user` resource seeds the `dev-user`
`leaflab_user` row, and the emulator enrols its boards with `dev-user`'s
enrolment codes. So emulator boards arrive already owned by `dev-user`: they
show in `/boards` in `leaflab-ui`, and `PushDeviceConfig` (with the local push
script or an API token) works on them with no claiming step.

Ownership is set by enrolment and the admin tools, not by first-come claiming
(see [ARCHITECTURE.md § Ownership and
authorization](ARCHITECTURE.md#ownership-and-authorization)). An unowned board
accepts no write from anyone.

To give a board that has no owner to `dev-user` by hand, run this `psql`
snippet against the dev database. It only touches boards with no current
owner, and the board shows data only from that point on, since the history
window starts when the ownership opens:

```sql
WITH u AS (
    INSERT INTO leaflab_user (oidc_sub, preferred_username, display_name)
    VALUES ('dev-user', 'dev-user', 'Local Dev')
    ON CONFLICT (oidc_sub) DO UPDATE SET last_seen_at = NOW()
    RETURNING leaflab_user_id
)
INSERT INTO board_owner_history (board_id, leaflab_user_id)
SELECT b.board_id, u.leaflab_user_id
FROM board b, u
WHERE NOT EXISTS (
    SELECT 1 FROM board_owner_history boh
    WHERE boh.board_id = b.board_id AND boh.valid_to IS NULL
);
```

This only applies to `AuthModeNone` — it is unreachable in `AuthModeOIDC`,
where the caller's real `sub` must go through `leaflab-ui`'s sign-in flow
exactly as any other user's would. `leaflab/scripts/push-config.sh` needs
the emulator's boards (or a board handed over as above) to be owned by
`dev-user`; see that script's header comment.

To test sharing locally, Tilt also seeds a second verified user, `dev-friend`
(`friend@localhost`), alongside `dev-user` (`dev@localhost`). Under
`AUTH_MODE=none` only, open any UI URL with `?dev_user=friend` to act as that
user (`?dev_user=dev-user` switches back), so a shared board can be viewed as
its recipient; see `ui/README.md` and `ui/ENV.md`.

---

## The Admin Role (M2)

LeafLab owns its own roles — `leaflab_user_role` (migration 016), an SCD2
grant table with `valid_from`/`valid_to`. This is **not** derived from OIDC
`realm_access.roles`; do not add a leaflab realm role to Keycloak. The only
role this milestone uses is `'admin'`, which gates the admin ownership RPCs
(`ListOwnedBoards`, `ReassignBoardOwner`, `ClearBoardOwner`, `ListUsers`) via
`LeafLabAPIServer.requireAdmin` in `leaflab/api/server.go`. It grants no
board-write access beyond those RPCs — `authorizeBoardWrite` never consults
it (FR5 has no admin exception). The admin role alone grants no access to
another user's content; audited support access is available in the web UI
only (started and ended by an admin on `/admin/support`), and no API token,
agent credential, notebook credential or agent tool carries it. See
[SUPPORT-ACCESS.md](SUPPORT-ACCESS.md) for the local Tilt verification path
(declared dev web client, psql admin grant, dev user cookie and smoke script).
Region and
placement writes have no admin
exception either: a location the caller does not own, including one with no
owner set, is answered `NotFound`, the same as an unknown id.

**Bootstrap: how the first admin comes to exist.** After this milestone's
migrations run, at least one user always holds `'admin'`, with no
role-grant UI action required (there is none — role grant/revoke is
`psql`-only until a later milestone):

- **Non-empty database at migration time:** migration 016 grants `'admin'`
  to the earliest existing `leaflab_user_id` directly, as part of the
  migration itself.
- **Empty database at migration time:** the migration's grant is a no-op
  (nothing to grant to yet). Instead, `leaflab-ui`'s sign-in handler
  (`upsertLeafLabUser` in `handlers_auth.go`) grants `'admin'` to whichever
  user is the *first* to ever sign in — checked and granted inside the same
  transaction as that user's `leaflab_user` row creation, so two people
  racing to sign in first cannot both become admin. Every sign-in after
  that first one is an ordinary user; the grant fires exactly once.

**Moving admin to a different user.** No UI exists for this — do it by hand:

```sql
-- Close the current admin's grant and open one for a different user, by
-- oidc_sub. Run as one statement so there is no window with zero admins.
WITH closed AS (
    UPDATE leaflab_user_role SET valid_to = NOW()
    WHERE role = 'admin' AND valid_to IS NULL
)
INSERT INTO leaflab_user_role (leaflab_user_id, role)
SELECT leaflab_user_id, 'admin' FROM leaflab_user WHERE oidc_sub = '<new-admin-sub>';
```

Revoking without granting a replacement (`UPDATE leaflab_user_role SET
valid_to = NOW() WHERE role = 'admin' AND valid_to IS NULL`) is possible but
leaves zero admins — nothing re-grants automatically once any admin grant
has ever existed, so do this only if you are about to open a new grant in
the same session.

---

## Upgrading: credentials become read-only

Release note for the owner. Once a release with change access is deployed:

- **Every existing API token and agent credential is read-only.** Tokens that
  pushed config or firmware offers (including `dev_ota`'s
  `LEAFLAB_API_TOKEN`) stop writing and are refused with a reason.
- **To write again with a token:** on the web UI's `/tokens` page, create a
  token with **Allow changes** ticked and replace the old one. An existing
  token cannot be upgraded.
- **To let an agent make changes:** on `/agents`, choose **Allow changes**.
- **Agent and export grants are deleted** (migration 034). Calls are refused
  until the user consents again, which needs the separate login client (see
  [AGENT-LOGIN-CLIENT.md](AGENT-LOGIN-CLIENT.md)). Connecting an agent runs
  consent. An export-only user can open `https://<ui host>/authorize` while
  signed in; the OAuth parameter error shown afterwards is expected.
- A grant consented through the separate client before migration 034 runs is
  deleted too; that user consents once more.

---

## Upgrading: you only see what you own

Release note for every user. Once this release is deployed:

- **Every user, admins included, now sees only boards they own**, those boards' sensors and readings, and their own locations. Other people's boards, sensors and locations are not-found.
- **Earlier history of boards that were released, reclaimed or reassigned, or are not yet claimed, is hidden, not deleted.** Nothing is removed from the database; the owner's view simply stops showing it.
- **Sole exception:** an ownership already open when this release is deployed, on a board with no earlier owner, keeps the full history. Note that any earlier ownership record, even the same user's, voids the full-history exception.
- **Claim unowned physical boards before upgrading** to keep their history visible. On the currently deployed release, an unowned board is claimed by enrolling it: issue an enrolment code (web UI `/flash` "new board", or `CreateEnrolmentCode` in the API), then write it to the board over USB (`//leaflab/sensorboard:provision --enrol-code ...`, or the browser flash flow). The code's issuer becomes the board's owner when the board enrols.
- **Saved notebooks or agent prompts** that name other people's boards, sensors or locations now get not-found. Update them to use your own board or location ids.
- **Locations with no owner** are given to the longest-standing admin. With no admin, they stay hidden until an operator sets an owner in the database.
- **A re-pair or reflash by the current owner changes nothing:** history and board name stay.

---

## Recovering a stuck board

No action is needed: no queue purge, SQL or reflash. Deploying the current processor and API is enough.

- **A queued manifest that moves a sensor name to new wiring** is ingested, and the messages behind it drain.
- **A message that can never succeed** (for example, undecodable) is attempted a few times, then moved to `<queue>-dlq` with one error naming the board. The queue keeps its existing arguments, so nothing is redeclared or lost.
- **A board holding a newer config version than LeafLab's records** answers `stale_version` to the next config sent to it, and LeafLab re-issues above it until the board accepts. The deploy itself sends nothing. The first config goes out when the board next sends its firmware report (on reconnect) and the config it reports holding differs from LeafLab's newest one, or with the next owner change or name drift. A board that stays connected and sends no report waits for one of these.

## Relationship to `//firmware`

LeafLab firmware is built on top of the board-agnostic libraries in [`firmware/`](../firmware/README.md):

- `firmware/sensor` — `ISensor` interface, `SensorReading`, `BH1750Sensor`, thermistor
- `firmware/i2c` — `II2CBus`, `ArduinoI2CBus`, `FakeI2CBus`
- `firmware/mqtt` — `MQTTWriter` sensor aggregator
- `firmware/network` — Wi-Fi + MQTT state machine

LeafLab board configs (`elegoo_config.cc`) wire together these libraries with concrete hardware addresses and pin assignments. The libraries themselves have no LeafLab-specific knowledge.
