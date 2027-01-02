# LeafLab — Architecture

## System Overview

```
┌─────────────────────────────────────────────────────────┐
│                    LeafLab Device (ESP32)                │
│                                                         │
│  sensorboard_dynamic_main.cc  ← boot: load NVS config  │
│    ↓                                                    │
│  *_dynamic_config.cc  ← hardware wiring (compile-time)  │
│    ↓ GetSensors() / GetBus()                            │
│  FirmwarePublisher                                      │
│    ↓ subscribes leaflab/<id>/config                     │
│    ↓ publishes manifest, readings, config/ack           │
└───────────────────────┬─────────────────────────────────┘
                        │ MQTT / TLS / Wi-Fi
                   MQTT Broker (RabbitMQ + MQTT plugin)
                        │ amq.topic exchange (leaflab.#)
               ┌────────┴────────┐
               │  leaflab/processor (Go)              │
               │  consumes AMQP, writes TimescaleDB   │
               └────────┬────────┘
                        │
               TimescaleDB (PostgreSQL)
                        │
               Dashboards / future API
```

`leaflab/emulator` sits in the same position as the physical ESP32 above —
it speaks the same MQTT wire contract ([`MQTT.md`](MQTT.md)) with synthetic
sensor values instead of real hardware. It is **dev-only and never
deployed**: `release_app`'s `deploy_unit = "none"`
(`emulator/BUILD.bazel`) keeps it out of `leaflab_chart` and every K8s
environment; `tilt up` is its only home. Like a real board it enrols with
`leaflab-device-api` and connects to the broker with its own JWT (local
RabbitMQ runs `rabbitmq_auth_backend_oauth2` against the device API's JWKS);
no shared broker user is configured. See
[`emulator/README.md`](emulator/README.md).

**Model pages render in the browser.** `GET /models/{id}` server-renders the model facts, size controls and default STL link. Customizing a model runs the OpenSCAD worker entirely in the signed-in user's browser and `leaflab-ui` keeps no render route, job or stored parameter state: the engine and script bundle are served as versioned assets and requested only on the first valid edit, and values never leave the page.

---

## Firmware Architecture

### Link-Seam Board Configuration

`sensorboard_main.cc` / `sensorboard_dynamic_main.cc` is a `cc_library` that calls
functions with no implementation in the library itself:

```cpp
firmware::II2CBus& GetBus();
pw::span<firmware::ISensor* const> GetSensors();
firmware::FirmwarePublisher& GetPublisher();
// dynamic targets also:
firmware::ConfigStore& GetConfigStore();
firmware::ConfigApplier& GetConfigApplier();
```

These are provided by a board-specific config file (`*_config.cc`) linked at build time.
Bazel selects the right config — no `#ifdef`, no runtime config, no YAML.

**Board config targets:**

| Target | Config file | Description |
|--------|-------------|-------------|
| `sensorboard` | `elegoo_dynamic_config.cc` | Single unified image — any Elegoo ESP32 wiring; sensors provisioned via `DeviceConfig` push |

Build: `bazel build //leaflab/sensorboard:sensorboard --config=esp32`
Flash: `bazel run   //leaflab/sensorboard:flash -- /dev/ttyUSB0`

### Hardware vs. Logical Configuration

**Runtime (via MQTT `DeviceConfig` push):**
- Which IC driver to instantiate (`chip_type`) and its I2C address + mux path
- Sensor logical name in MQTT topics and manifest
- Enabled/disabled per sensor
- Poll interval per sensor
- Region assignment (`region_id` stays on the wire, but the device ignores it — placement is written server-side by `leaflab-api`'s `PlaceSensor` RPC directly against Postgres, never by the config push/ack path)

Config is persisted to NVS and loaded on boot — no reflash needed to add sensors or change names. See [`MQTT.md`](MQTT.md) for the full config flow.

### Non-Blocking Sensor Reads

Sensors with hardware measurement delays (BH1750 needs 180 ms) use a state machine:

```
Init() → send power-on + trigger
Read() → if elapsed >= 180ms: read result, re-arm
         else:                return cached value
```

The clock function (`millis` on device, a stub in tests) is injected at construction. `loop()` never blocks.

### Host Testability

Every layer is testable without hardware:

| Layer | Test double |
|-------|------------|
| I2C bus | `FakeI2CBus` — records transactions, preset responses, error injection |
| Sensors | `FakeSensor`, `RecordingSensor` — configurable values + call counts |
| MQTT publisher | `FakePublisher` — captures published messages |
| Wi-Fi / MQTT hooks | Inline stubs in test files |

All `//firmware/...` tests run with `bazel test //firmware/...` on the host.

---

## Data Pipeline

### Message Flow

```
FirmwarePublisher.OnConnect():
  1. Subscribe to leaflab/<device_id>/config
  2. Publish "online" to leaflab/<device_id>/status
  3. Publish DeviceManifest to leaflab/<device_id>/manifest (retained)

FirmwarePublisher.PublishReadings():
  for each enabled sensor:
    if Read() returns valid: publish SensorReading to leaflab/<device_id>/sensor/<name>

FirmwarePublisher.HandleConfigMessage():
  1. Decode DeviceConfig; reject if version ≤ current
  2. Match each SensorConfig entry to a sensor by (mux_path, i2c_address)
  3. Apply name, enabled, poll_interval overrides
  4. Save config to NVS
  5. Re-publish DeviceManifest with updated names
  6. Publish DeviceConfigAck with accepted=true
```

### Go Processor Handlers

| Routing key | Action |
|-------------|--------|
| `leaflab.<dev>.manifest` | Upsert board, upsert sensors (waiting rename, then name, then hardware address; see DATA.md), populate sensor cache |
| `leaflab.<dev>.sensor.<name>` | Cache lookup → insert `sensor_reading` row with config_version stamp; `<name>` may span several words (`.` or `/` in the name), and an unknown name is retried for 2 minutes |
| `leaflab.<dev>.config` | Decode `DeviceConfig`, persist as JSONB to `device_config` table |
| `leaflab.<dev>.config.ack` | Mark accepted, update config version cache — never a placement write (NFR4: `PlaceSensor` is the sole writer of `sensor.region_id` / `sensor_region_history`) |

---

## Database Schema

```
board                       — one row per physical device (device_id = eFuse MAC)
  └── sensor                — one row per physical sensor; stable across renames
        ├── sensor_name_history   — SCD-2 name history (valid_from / valid_to)
        ├── sensor_hw_history     — physical address history (valid_from / valid_to)
        ├── sensor_region_history — region assignment history (valid_from / valid_to)
        └── sensor_reading        — time-series fact table (TimescaleDB hypertable)

sensor_type               — illuminance / temperature / humidity / etc.
region                    — hierarchical location tree (Room → Shelf → Pot)
plant / plant_type        — plant instances and their taxonomy (soft-delete via removed_at)
device_config             — pushed DeviceConfig blobs as JSONB, with accepted flag
sensor_chip               — known chip models (BH1750, SHT3x, ...)
sensor_chip_address       — known valid I2C addresses per chip (for manifest validation)
sensor_chip_type          — many-to-many: which measurement types each chip produces
firmware_release          — imported production builds; immutable apart from one withdrawal
firmware_release_flash_part — USB flash-set parts of a release; immutable, child of firmware_release
firmware_release_approval — owner approval per board; at most one pending
firmware_promotion        — this environment's promotion history, copied from App Registry
household                 — a household, managed by its creator (SCD-2)
  ├── household_membership — open membership per user, one manager per household (SCD-2)
  ├── household_invitation — pending invitation to one account (SCD-2)
  └── household_share      — a board or location grant to the owner's household (SCD-2)
```

All three `*_history` tables are SCD-2 using the uniform `valid_from` / `valid_to` column convention. `valid_to IS NULL` is the current open row; a partial index makes that lookup O(1).

### Key Design Decisions

- **`sensor` is a stable dimension anchor.** A rename via `DeviceConfig` closes the old `sensor_name_history` row and opens a new one — the `sensor_id` (and all reading history) is unchanged. Continuity of data across renames is the primary reason the sensor table exists as a separate entity rather than denormalizing into readings.

- **`sensor.region_id` is a current-value cache.** `sensor_region_history` records every assignment with open/closed intervals (`valid_to IS NULL` means current). Historical readings carry a snapshotted `region_id` at insert time, so location is preserved even when the sensor moves. The sole writer of both is `leaflab-api`'s `PlaceSensor` (FR7) — the device-config ack path never writes placement (NFR4).

- **`sensor.mux_path` is JSONB.** Supports arbitrary-depth mux cascades (`[]` = direct on root bus, `[{muxAddress, muxChannel}, ...]` ordered outer→inner). A functional unique index on `(board_id, i2c_address, sensor_type_id, mux_path::text)` prevents duplicates.

- **JSONB in DB, binary nanopb on device.** `protojson.Marshal` produces human-readable JSONB in `device_config.config_json`, enabling SQL queries on sensor configs without a proto client. The device uses nanopb binary encoding in NVS — smaller and faster for a constrained environment.

- **Config version stamped on readings.** `sensor_reading.config_version` records which `DeviceConfig` was active when the reading was written, enabling queries like "show me readings taken under this config version."

- **`sensor_reading.valid` is always `true` today** but reserved for future anomaly marking (e.g. I2C failure rows, out-of-range flags). Rows are always inserted so gaps in the time series are explicit rather than invisible.

- **Config versions are time-based.** A board rejects a version at or below the one it saved, which the server cannot read, so versions are Unix milliseconds and a `stale_version` answer is re-issued with a higher one (`MQTT.md` "Config versions").

- **`device_config` is the board-state history.** Each accepted config version represents a "validity window" for the board's running configuration. The view `v_board_state_history` flattens this into a SCD-2-shaped representation (`valid_from` / `valid_to`) using a window function.

---

## Query Layer — Analytical Views

Seven `v_` views (defined in migration 012) are the contract between the processor's write path and downstream consumers (Grafana panels, ad-hoc SQL). **All join logic lives in these views; consumers should not replicate it.**

```
v_region_path                  — recursive region hierarchy (path_ids[], path_name)
v_sensor_current               — current sensor state (name, type, chip, board, region)
v_board_state_history          — SCD-2 shaped device config history
v_board_state_current          — latest accepted config per board
v_sensor_reading_enriched      — workhorse: reading + all dimensions (no fanout)
v_sensor_reading_with_plant    — reading × active plants at recorded_at (may fanout)
v_sensor_reading_with_config_debug — reading + full config_json (debug)
```

The enriched view uses `sensor_reading.region_id` (the insert-time snapshot), not the sensor's current region — reads are historically accurate for region even when sensors move. Its region path (ancestor chain) is resolved by walking `region_parent_history` as of the reading's `recorded_at` (migration 018, FR4): re-parenting a region never changes the roll-up of readings recorded before the re-parent. `v_region_path` keeps resolving the current tree — that stays correct for current-state consumers like the region tree view (FR6).

See [DATA.md](DATA.md#analytical-views) for the full view reference and example queries.

Every chart and figure about sensor readings goes through the single `QueryReadings` RPC in `leaflab-api` (`leaflab/api/query.go`). It returns labelled series over `[from, to)` either raw or bucketed at one shared width chosen to fit `max_points`, with no maximum range cap. `GetSensorReadingHistory` remains the raw single-sensor history contract. Exports use `ExportReadings` (`leaflab/api/export.go`), which applies the same ownership and history-window rules to raw rows.

---

## API Authentication (M1→M2, NFR1, NFR2)

`leaflab-api` was deliberately **half-authenticated** through M1: a
leaflab-local wrapper interceptor (`leaflab/api/auth.go`) gated only the
three read RPCs M1 added — `ListBoardsWithState`, `GetBoardDetail`,
`GetSensorReadingHistory` — behind `libs/go/grpcauth`, an explicit allowlist
keyed by full method name. `PushDeviceConfig`, `GetDeviceConfig`, and
`ListBoards` predated M1 and stayed unauthenticated so the operator's
existing `grpcurl` config-push path (`leaflab/scripts/push-config.sh`) and
`leaflab/Tiltfile` (which sets no OIDC config) kept working unchanged.

That was safe only because M1 added no write path: authenticating a write
RPC without also authorizing it (deciding *who* may push what) would not
have changed who could push a config, so there was no exposure gap to leave
open by deferring it. M2 closed that gap — see "Ownership and
authorization" below. See `leaflab/api/ENV.md` for the auth environment
variables and the two-OIDC-client requirement, and `libs/go/grpcauth` for
why the per-method policy lives in `leaflab/api/` rather than in the shared
library.

---

### Workstation (CLI) access

`leaflab-api` validates any OIDC bearer token for its audience, so an operator's CLI authenticates with a token from the OIDC device/CLI flow (same issuer and audience as the UI's service token; the subject must already map to a `leaflab_user`, i.e. have signed in once). No UI session is involved. `QueueDevOffer` is owner-only via `authorizeBoardWrite`. `GetBoardFirmwareStatus` and `GetBoardFirmwareHistory` read through `visibleBoard`, so any other caller gets NotFound, and count only reports, approvals and dev-offer commits dated from the current ownership's start (a `full_history` owner keeps all of them). Offers live in `firmware_offer` (durable object key); `leaflab-device-api` presigns a 15 minute URL per `/v1/token` response and never logs it.

**Production releases.** Release CI calls `ImportFirmwareRelease(build)`; `leaflab-api` reads that build's record and signed image from App Registry, verifies the header against the production keys embedded at build time from `firmware/network/signing_keys.cc`, requires a build newer than every earlier release, and copies the image into its own bucket. Publishing, approving and installing imported builds need no App Registry call at request time. Settings are in `api/ENV.md`.

**Promotion gate.** App Registry promotion decides what a LeafLab environment shows. A board without dev updates sees, may approve and is offered only releases ever promoted to that environment whose build is no newer than the one promoted now; a board whose latest report has dev updates on gets every published release. After a rollback a pending approval for a newer build stays pending, is not offered, and resumes if that build is promoted again. `leaflab-api` keeps the environment's history in `firmware_promotion`, replaced wholesale by re-reading `ListPromotions`; the view `firmware_promoted_release` is the one definition of "promoted" for the API and `leaflab-device-api`. It re-reads on App Registry's `promotion.*` events (exchange `app-registry.htmxsse`, on App Registry's vhost), on each (re)subscribe, on startup and on a slow backup timer. A failed read keeps the last history, so an environment that has never read the registry offers non-dev boards nothing new.

**Release approval.** `ApproveRelease` is owner-only (no admin bypass) and refuses a board whose only report predates the current ownership, or that has not reported its build, a withdrawn release, a build not newer than the board's anti-rollback mark, or a hardware target mismatch. A board without dev updates is also refused a release that is not promoted (above). It supersedes the board's pending approval and open dev offer, then publishes `ota_check` to the board; an online board also checks for an offer every 3-4 minutes, and an offline board gets it at its next credential exchange. `leaflab-device-api` adds the offer to `/v1/token` (precedence with dev offers: `deviceapi/README.md`), and `leaflab-processor` marks the approval installed when a firmware report shows the approved build running. On the owner's board page every view shows the running build and any pending approval; the Build history tab adds dev-update mode, the last update result and the releases for the board's hardware target with their state on this board (`GetBoardFirmwareHistory`, withdrawn releases included; without dev updates, only promoted ones plus any the board runs or has approved in its current ownership).

**Browser flashing.** A signed-in user can flash a USB-connected board from `/flash` in current Chrome or Edge (Web Serial); the flow logic lives in `leaflab/browserflash` and the page serves every script, wasm module and stylesheet from LeafLab's own origin under a strict CSP. It downloads every part of the newest release promoted in that environment, not withdrawn, and compatible with the board's chip type and flash size, verifying each recorded digest before writing; a release published without the complete USB flash set stays over-the-air only. **Browser flashing needs a release published with a flash set and promoted** in that environment; with no such release or an incompatible chip, nothing is written. The flow offers new-board, routine re-flash (the default for an existing board, preserving the device credential, anti-rollback mark, sticker password and untouched settings) or re-enrol from scratch (never preselected, its own confirmation, erases identity and writes a new one), refuses a board owned by another user, fetches a fresh enrolment code from `POST /flash/enrolment-code` only when the board cannot keep its credential, and reports the board's return through `GetBrowserFlashCheckIn`. The Wi-Fi password, sticker password and device credential stay between browser and board, never sent to LeafLab or logged; enrolment codes are stored only as hashes.

**Needs-approval notice.** A board needs approval when an approvable release (published, matching hardware target, newer than the anti-rollback mark) carries a trust-anchor marker different from the one the board last reported, and the newest such release is neither pending nor installed for it. Only the marker is compared, so USB-flashed and dev images count; a report with no marker never does. The owner's board list shows the notice (`ListBoardsWithState`, batched across boards) and every tab of the board page carries the notice and its approve action.

## Ownership and authorization (M2, NFR1, FR5, FR6, FR7)

`authenticatedMethods` in `leaflab/api/auth.go` now fences every RPC —
including `PushDeviceConfig`, `GetDeviceConfig`, and `ListBoards`, which
stayed open through M1. Authentication alone (a valid token) is not
authorization to write, though: `PushDeviceConfig` — and every future
caller-invoked board write (`RenameBoard`, `RenameSensor`) — additionally
goes through the single chokepoint `authorizeBoardWrite`
(`leaflab/api/server.go`), which:

- resolves the caller's `grpcauth.Claims.Subject` to a `leaflab_user_id` via
  `callerUserID`/`GetLeafLabUserIDBySub` — `codes.PermissionDenied` if the
  subject has no `leaflab_user` row (leaflab-api never creates one; that
  stays leaflab-ui's exclusive job on sign-in, LB1);
- reads the board's current owner from `board_owner_history` (SCD2, `valid_to
  IS NULL` = current; absence of an open row = unowned, never a `NULL` owner
  on an open row);
- denies (`codes.PermissionDenied`) both a non-owner caller **and** a write
  to an unowned board (FR6); first-come claiming is retired, ownership comes only from
  enrolment codes;
- consults no role information — FR5 has no admin bypass here. Admin write
  access to boards it does not own is out of scope beyond the dedicated
  reassign/clear RPCs.

`ReassignBoardOwner` and `ClearBoardOwner` (FR12, FR13) are the one
exception to "no role information" above: both are gated by a separate
chokepoint, `requireAdmin` (checked first, before any repository access),
not `authorizeBoardWrite` — they are the only writes in this milestone an
admin may make to a board it does not itself own, and that admin grant
confers no other write access (an admin is still denied by
`authorizeBoardWrite` on `RenameBoard`/`RenameSensor`/`PushDeviceConfig` for
a board it doesn't own). Both are SCD2 close-and-open (reassign) or
close-only (clear) against `board_owner_history`, same as every other
write to that table — never an in-place `UPDATE` of `leaflab_user_id`.

**Release and hand-over.** `ReleaseBoard` is owner-only: it closes the
ownership row and the device credential, so the next `/v1/token` exchange is
refused (the existing broker login lasts up to 24 hours), and the board can be
enrolled again with an ordinary code. Every ownership change (release,
reassign, clear, enrolment of an unowned board) cancels the board's pending
release approval and open dev offers, and closes its open sensor changes so
the previous owner's pending state never reaches the next one. Firmware
history shows approval states from the current ownership period only. Readings
are owner-scoped in `QueryReadings` (below); `board_owner_history` intervals say
whose period each falls in.

M3's region lifecycle RPCs (`CreateRegion`, `RenameRegion`, `ReparentRegion`)
add a second per-owner write chokepoint, `authorizeRegionWrite`
(`leaflab/api/server.go`). A region write succeeds only for the region's
current `owner_leaflab_user_id`; it does not consult the admin role, the same
as `authorizeBoardWrite`'s M2-FR5 no-exception rule. A region the caller does
not own is answered `NotFound`, identical to an unknown id. `CreateRegion` needs no fence beyond
authentication: the creating user becomes the region's owner at creation,
and nesting a new region under another user's region creates a region you
own — it edits no one else's. The parent must be a region the caller can
see; another user's region is `NotFound`, as an unknown id is. Regions whose owner column is NULL
(pre-M3 rows) have no owner to match, so no caller passes.
Re-parenting never changes ownership, and the cycle check (parent = self
or a descendant → `codes.FailedPrecondition`) runs after authorization, via
a single recursive-CTE ancestor walk (`Repository.ReparentCreatesCycle`).
A household member who sees the owner's location through a household share
is refused `RenameRegion`, `ReparentRegion` and `CreateRegion` under it with
the belongs-to-the-owner message (M17-07); a region they neither own nor see
is still `NotFound`.

One access rule (`Repository.Access`, `leaflab/api/access.go`) answers per
(user, thing) whether the caller may see or change a board, region or sensor,
the access level, which field classes may be disclosed, the earliest readable
date, any reading limit by location and time, and which grant allowed it (kind
plus grant row id). Its grant kinds are an extensible set held in that rule
alone: `owner` comes from the open `board_owner_history` row, `household-board`
from an open `household_share` row for the caller's own open household whose
ownership period is still open (M17-04; `household-location` is the matching
location grant, honoured by M17-05), `friend` from
an open `board_share` row whose ownership period is still open, and `support`
from an active `support_access` row whose requesting admin is still an admin
and whose target still owns the board. A support grant is view-only, requested
only by the web UI's own login client (`GRPC_WEB_CLIENT_ID`) through the
`x-leaflab-support-access` metadata (in `GRPC_AUTH_MODE=none`, the opt-in
`LEAFLAB_DEV_WEB_CLIENT_ID` gives AuthModeNone dev claims that azp; see
[SUPPORT-ACCESS.md](SUPPORT-ACCESS.md)), reports its access id, and yields only
what the target currently owns within the target's current ownership window.
A support grant discloses the same broad classes as ownership (board and owner
names, sensors, readings, locations, configuration, wiring, changes and
firmware) but never enrolment codes or owner contact, and it never includes
content shared with the target. A support view request answers for the target
only, never mixed with the admin's own boards. A support access records every
viewed item with its name as kept when viewed; the target's own trail
(`GET /support-trail`, `ListSupportTrail`, `GetSupportNotice`,
`MarkSupportTrailOpened`) is append-only and web-sign-in only, and every
signed-in page shows a new-visit notice until the owner opens the list.
A friend grant is view-only on the board and its sensors, discloses only the board name, owner
display name, sensor names/types/units and readings, and uses the owner's
history window (`full_history` respected, earlier-retired sensors hidden).
Regions, configuration, wiring, sensor changes, firmware, enrolment state and
owner contact are never disclosed to a friend. A household board grant is
help-run (M17-07): it discloses what the owner sees within the current
ownership — board and owner names, sensors (including those added or rewired
after the share, with their wiring and change history), readings,
configuration, locations the caller may see and firmware status — but never
enrolment codes or owner contact, and no owner email. A current household
member may also rename the board, add, rewire, rename, retire and undo-retire
its sensors, enable/disable and set poll intervals, push its configuration,
and place the board or its sensors in the owner's locations shared with that
household; the board stays the owner's and every such change is recorded in
`board_change_log` under the member (`board_change_log.go`). The actions that
stay with the owner are refused for a member by every route with one message
saying the action belongs to the owner (`ownerOnlyRefusal`,
`household_member_change.go`): release, repair code, web flash
(`CheckBrowserFlashBoard` refuses before anything is sent to the device),
approve firmware, request or queue a development build, share or unshare
(`ShareBoard`, `ShareWithHousehold`, `EndBoardShare`,
`EndHouseholdShare`), and creating, renaming or moving the owner's locations.
Friend grants and
location-only viewers stay view-only for every write, and the admin role gains
nothing. A caller holding both a
household and a friend grant on one board gets the wider household answer.
A location the household has not also been shared (`household_share.region_id`,
read in M17-05) is not named: the board and its sensors report
`placed_somewhere_not_shared` with the region id, name and location path left
empty, which is distinct from being unplaced (all unset, flag false). That
placement is also out of a member's reach (M17-07): a member may place the
board or a sensor only in the owner's locations shared with the household, and
a member change that would move or clear a hidden placement is refused with
the belongs-to-the-owner message instead of silently dropping it. A friend
grant is never told the placement at all. A household location grant grants
view-only access to the shared location and the owner's locations beneath it
over recorded `region_parent_history` (inferred history never matches a
reading), and to the owner's sensors currently placed there; it discloses
friend field classes plus the shared-subtree location names, and carries the
location window in its `ReadingLimit`: the subtree's region ids and the
`[From, To)` window from the board's current ownership start and the share's
start. Only readings and placement periods recorded in a location while it was
within the shared subtree are visible; a reading whose only match is inferred
tree history is withheld, other owners' locations and sensors are not covered,
and moving a sensor out ends access to it. Combined with a household board
share the caller gets the wider household board view, and locations shared
this way are named on that board. Member writes and the owner-only refusals
on a shared board are described above (M17-07); reads still report the member's
access level as `change` for a board and `view` for a location. Every caller (`visibility.go`,
`server.go`, `query.go`, `export.go`, `membership.go`, `sensor_timeline.go`,
`sensor_change_server.go`, `browser_flash.go` and the firmware reads) consumes
that answer and adds no access filter of its own; `ListVisibleBoards`,
`ListVisibleRegions`, `HiddenSensorIDs`, `visibleBoard`, `visibleSensor`,
`visibleRegion`, `authorizeBoardWrite`, `authorizeBoardOwner`,
`authorizeRegionWrite` and `authorizeRegionOwner` all derive from it.
Board and sensor changes compose from the board's stored state and desired
changes under a per-board write lock (`lockBoardWrite`), so an owner's and a
member's concurrent edits never compose from stale state and overwrite each
other's change; a change that clashes with one already wanted on the same
field is refused by validation rather than dropped. Setup-agent proposals
(`setup_proposals.go`) keep the proposing user's own change setting and
proposal ownership, apply as the proposer under the same authorization, and
are refused at apply when the member's access has ended in between.

Board reads are own-only by default for every caller, admins included: list
RPCs cover owned boards unless `include_shared` is set or a shared board/sensor
id is named, and set `shared_left_out` when shared content was left out.
`ListBoards`, `ListBoardsWithState`, `GetBoardDetail`, `ListSensors`,
`ListSensorTypes`, `QueryReadings`, `ExportReadings` and the history/timeline
responses name each owner covered and the caller's access level.
`GetRegionTree` is own-only by default with `shared_left_out`, and
`include_shared` or a named shared root adds the household's shared locations
with `access_level` `view` and their sensor counts; `ListSensors`,
`ListSensorTypes`, `QueryReadings`, `ExportReadings` and
`GetSensorReadingHistory` also serve location-shared sensors (opt-in by
`include_shared` or a named sensor or shared location), narrowed by the same
location window. A board or
sensor the caller cannot see gets the same `NotFound` as an unknown id, and an
account with no `leaflab_user` row sees no boards. `GetBoardDetail` and the
friend view withhold readings, regions and sensors from before the owner's
history window, drop sensors retired before that window, and never expose a
friend's location, wiring or configuration fields. `GetDeviceConfig`,
`GetSensorWiringHistory`, `ListSensorChanges`, `GetSensorChange` and the
firmware reads answer `NotFound` (or `Found: false` for config) for shared
boards; `GetBoardSensorTimeline` serves the friend-limited sensor timeline with
wiring and regions blanked. A household board grant is served as the owner
would be served on those reads within the current ownership, with locations
outside the caller's visible regions blanked or reported as
`placed_somewhere_not_shared`; browser flash check-in and flashing stay
owner-only (a member calling `CheckBrowserFlashBoard` gets the
belongs-to-the-owner refusal), and no owner email or contact is disclosed. History before the owner's window is clamped away
(`visibility.go`'s `VisibleBoard`). `ExportReadings` re-checks access before
each chunk and fails with an error rather than truncated success when an
ownership change or withdrawn share ends access mid-stream.

The history window starts at the current owner's `valid_from`. Migration 040's
`full_history` flag keeps everything for the one ownership already open at the
upgrade on a board with no earlier ownership record; every ownership inserted
later defaults to FALSE and sees only its own period. Migration 044 adds
`board_share` (ended shares kept, no rows backfilled so nothing is shared after
upgrade; closing an ownership period ends the board's open shares in the same
transaction) and `leaflab_user.email_verified` (default FALSE). Migration 047
adds `household_share` (ended rows kept, no rows backfilled so nothing is
shared with any household after upgrade; closing an ownership period ends the
board's open household shares, dissolving a household ends all of its open
household shares, and a member leaving or being removed ends the shares that
member created — each in the same transaction, so a share never revives on
rejoin). Locations with
no owner at the upgrade go to the longest-standing admin, or stay hidden from
everyone when there is no admin.

Households (`household`, `household_membership`, `household_invitation`;
migration 046) are per-user groups managed by their creator. The household
RPCs (`CreateHousehold`, `InviteToHousehold`, `RespondToInvitation`,
`RemoveMember`, `CancelInvitation`, `LeaveHousehold`, `GetHousehold` in
`leaflab/api/household.go`) are web sign-in only: API tokens, agent, notebook
and export credentials, setup-agent claims and agent/export grant sign-ins are
refused, and an admin gains nothing for another user. An invitation is by
exact verified sign-in email, resolved by M15-04's `FindShareRecipientByEmail`
and refused with its one recipient message for no account, several accounts or
an unverified email; it binds the invitee account and grants nothing until
accepted. A user holds at most one open membership (a partial unique index,
which also settles concurrent accepts), and a household has one open manager
its creator. `GetHousehold` shows a member the member names and the manager,
shows the manager the pending invitations, shows an invitee only their own
invitation and its inviter, and shows an outsider the same empty answer as a
user in no household. Removing a member, leaving and dissolving all end a
membership through one code path (`endHouseholdMembership`) so household
shares can be ended in the same transaction; the manager leaving dissolves
the household, ending every open membership and pending invitation.

Household shares (`household_share`; migration 047) extend that rule to
boards and locations. `ShareWithHousehold` shares one chosen board or location
with the caller's own household: the caller must own the item and be in a
household, and it is web sign-in only (API tokens, agent, notebook and export
credentials, setup-agent claims and agent/export grant sign-ins are refused,
and an admin gains nothing). A board share binds the board's current ownership
period; a location share names a region the sharer owns. `EndHouseholdShare`
closes one open share of the caller's own item, recording the end time and
ender; ended rows are kept and never reopen. A household member who helps run
the shared item gets the belongs-to-the-owner refusal (`ownerOnlyRefusal`);
any other caller gets the same `NotFound` as an unknown share id, and the next
request, existing credential
or open export stream gets nothing: the item reads as nonexistent.
`ListShares` returns both directions for friend and household shares alike,
naming the owner, the shared item, whether access is view or help-run (a
household board share is help-run; a household location share is view), since
when and, from the owner's side, the household manager it is shared with. A
new board or location never becomes shared by itself except through an
existing location share (M17-05), and sharing never affects ingestion.

`QueryReadings` (`query.go`) applies the same rules to every series, count and
figure: boards, sensors, regions and sensor types the caller cannot see are
`NotFound` when named, the same as ids that do not exist; with no `board_ids`
the board filter is every board the caller owns, and a caller who owns none
gets an empty answer. Each sensor's readings start no earlier than its board's
ownership window (`VisibleBoard.Clamp`). A sensor reached through a household
location share is narrowed to the location window: only readings whose recorded
region was within the shared subtree while it was shared and inside the board's
current ownership and the share's start are counted or returned, with inferred
tree-history matches withheld; chart buckets, latest values, extremes and
averages are computed only from those rows. Region walks descend only into
regions the caller may see, and location paths name only visible regions
(owned plus shared locations).

**Two carve-outs that are not covered by this fence, by design:**

- **Device-originated writes.** Manifest, status, sensor readings, and
  config acks arrive over AMQP into `leaflab-processor`, never through this
  gRPC surface. No ownership check applies to them, whether the board is
  owned or unowned — the fence is a gRPC-layer concept and this traffic
  never reaches it.
- **FR9's corrective push.** `leaflab-processor`'s `handleManifest` compares
  each sensor's device-reported name against the name the DB held for that
  sensor immediately before the manifest's own writes; a difference means a
  rename (FR4) or config push (FR8) the device hasn't actually persisted to
  NVS. On a difference, `leaflab-processor` composes and publishes its own
  corrective config push internally, using the same
  `leaflab/configcompose.Compose` `PushDeviceConfig` uses. It
  supplies no caller-originated content (every value is already-committed DB
  state written by an owner's own FR4-authorized rename) and never touches
  `PushDeviceConfig`. There is no service-identity/machine-auth concept in
  this repo's `grpcauth` usage, and none was introduced to accommodate this
  path. NFR4 bounds this from looping or storming with two Postgres-backed
  guards (concurrent-outstanding and sequential/reconnect-storm, capped at 3
  attempts) — see `MQTT.md`'s "Corrective config push (FR9 / NFR4)" section
  for the full mechanism.

`PushDeviceConfig` also no longer implicitly registers a board: an unknown
`device_id` is `codes.NotFound`, not a silently-created row (a caller must
not be able to conjure a board by pushing to an unregistered `device_id`).

**`PushDeviceConfig` composes, rather than passes through, the published
config.** Once `authorizeBoardWrite` clears the caller, it builds the board's
full sensor list with `configcompose.Compose` — the same composer
`leaflab-processor`'s automatic sends use — from the sensor inventory, the
last accepted config, the owner's open changes and what this push changes. A
single-sensor push therefore never removes the board's other sensors. See
`DATA.md`'s "Config Push & Sensor Placement". It also resets the NFR4
corrective-push counters for exactly the sensors the caller named
(`configcompose.TouchedSensorIDs`), in the same transaction as the version
insert.

---

**Access registries and the caller matrix.** Every LeafLabAPI method has one
entry in `apiAccessRules` (`leaflab/api/access_inventory_test.go`), grouped as
current, history, board-write or ownership-write, and declaring both a
shared-content rule and what an honoured support-access request does on it
(served, refused or unaffected); every web UI route has a rule in
`webAccessRules` and a support-access rule in `webSupportRules`, every agent
tool in `toolAccessRules`, and every export format in `exportAccessRules`
(`leaflab/ui/access_inventory_test.go`), all with a declared support-access
rule. The registry tests fail when a method, route, tool or export path has no
rule, a rule names nothing registered, or a rule's shared-content or
support-access column is missing or unknown. New grant kinds and caller kinds
are named once in `leaflab/callermatrix` so M16 admin support
(`SupportCallers`: active, ended, for a different user, none) and M17
household/location shares extend the same lists. Every API method, web UI
route, agent tool and export path is checked as a signed-in admin with an
active support access, an ended one, one for a different user and none: an
honoured support request follows the declared rule, and every request not
made for the support view (ordinary pages, direct reads, lists, agent results,
export files, and token, agent, notebook or grant callers even when they send
the metadata) answers identically to having none. Support access is available
in the web UI only: no agent tool offers, starts, ends or uses it, and MCP
server instructions, tool help and `leaflab/mcp/README.md` say so.

The two-owner suite (`leaflab/api/two_owner_*_integration_test.go`, fixture in
`two_owner_fixture_integration_test.go`) runs one case per method in
`twoOwnerCases` on a real database and the real interceptor chain, with two
owners, an admin, a sign-in with no user row, a friend share, a former grantee,
and token-page, notebook, agent and grant callers. `TestTwoOwner_API` fails
when a declared method has no case, `TestTwoOwner_SharedCallerMatrix` runs every
method as owner, friend, former grantee and unrelated user against its declared
shared rule, and credential transports are checked separately. `leaflab/ui`
and `leaflab/mcp` have matching shared-read/shared-tool caller matrices, and
`TestAccessScope_NoSurfaceFiltersForItself` (`leaflab/api/access_sql_scope_test.go`)
fails when an API, UI or MCP surface queries the grant tables instead of using
the access rule. GRPC reflection is the only unauthenticated API surface besides
the public device and sign-in paths; `TestTwoOwner_ReflectionSchemaOnly` pins it
to schema only.

## Relationship to `//firmware`

LeafLab firmware is built on top of the board-agnostic libraries in [`firmware/`](../firmware/README.md):

- `firmware/sensor` — `ISensor`, `BH1750Sensor`, `SHT3xDevice`, `CCS811Device`
- `firmware/i2c` — `II2CBus`, `ArduinoI2CBus`, `TCA9548ABus`, `FakeI2CBus`
- `firmware/mqtt` — `FirmwarePublisher` (manifest, readings, config sub/ack)
- `firmware/network` — Wi-Fi + MQTT state machine, TLS via `WiFiClientSecure`
- `firmware/config` — `ConfigStore` (NVS), `ConfigApplier` (sensor name/enabled overrides)
- `firmware/credentials` — NVS provisioning for Wi-Fi and MQTT credentials
- `firmware/device_id` — stable eFuse MAC-based device ID

LeafLab board configs (`*_config.cc`) wire these libraries to concrete hardware addresses and pin assignments. The libraries themselves have no LeafLab-specific knowledge.

## Board events

leaflab-processor publishes `sensorchange.BoardEvent` JSON (`board_id`, `kind`)
to the `leaflab-events` topic exchange under routing key `board.<board_id>`
when a sensor change's status may have moved (`change_status`), a board's
reported sensors differ (`sensor_report`), or a sensor is first read
(`first_reading`). Events are best-effort hints to re-read through leaflab-api;
they can repeat, including after a processor restart.

leaflab-ui consumes them (`libs/go/htmxsse`) and pushes a re-rendered,
form-free status region to open board pages over SSE; an 8 s heartbeat covers
missed events and a missing broker.
