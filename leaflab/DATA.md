# LeafLab — Data Model & Flows

## Entity Relationships

```mermaid
erDiagram
    board {
        bigserial board_id PK
        varchar   device_id UK
        varchar   name
        bigint    region_id FK
        timestamptz registered_at
        timestamptz last_seen_at
    }

    sensor_type {
        bigserial sensor_type_id PK
        varchar   name UK
        varchar   default_unit
    }

    sensor {
        bigserial   sensor_id PK
        bigint      board_id FK
        bigint      sensor_type_id FK
        bigint      region_id FK
        varchar     name
        varchar     unit
        int         i2c_address
        jsonb       mux_path
        timestamptz registered_at
        timestamptz last_seen_at
        int         corrective_push_attempts
        bigint      corrective_push_outstanding_version
    }

    sensor_name_history {
        bigserial   sensor_name_history_id PK
        bigint      sensor_id FK
        varchar     name
        timestamptz valid_from
        timestamptz valid_to
    }

    sensor_hw_history {
        bigserial   history_id PK
        bigint      sensor_id FK
        jsonb       mux_path
        smallint    i2c_address "NULL = not recorded"
        timestamptz valid_from
        timestamptz valid_to
    }

    sensor_change {
        bigserial   sensor_change_id PK
        bigint      board_id FK
        text        kind "add or rewire"
        text        chip_type
        smallint    i2c_address
        jsonb       mux_path
        jsonb       sensors
        timestamptz submitted_at
        bigint      submitted_by_user_id FK
        uuid        submitted_by_credential_id
        bigint      first_sent_version
        bigint      last_sent_version
        timestamptz answered_at
        boolean     accepted
        text        answer_reason
        timestamptz reported_at
        timestamptz first_reading_at
    }

    board_change_log {
        bigserial   board_change_log_id PK
        bigint      board_id FK
        timestamptz changed_at
        bigint      actor_user_id FK
        uuid        actor_credential_id "no FK"
        text        change_kind
        bigint      sensor_id "no FK"
        text        summary
        jsonb       previous_value
        jsonb       new_value
    }

    sensor_measure_history {
        bigserial   history_id PK
        bigint      sensor_id FK
        bigint      sensor_type_id FK
        varchar     unit
        timestamptz valid_from
        timestamptz valid_to
    }

    region {
        bigserial   region_id PK
        bigint      parent_region_id FK
        varchar     name
        text        description
        timestamptz created_at
        bigint      owner_leaflab_user_id FK
    }

    region_parent_history {
        bigserial   history_id PK
        bigint      region_id FK
        bigint      parent_region_id FK
        timestamptz valid_from
        timestamptz valid_to
        boolean     inferred
    }

    sensor_region_history {
        bigserial   history_id PK
        bigint      sensor_id FK
        bigint      region_id FK
        timestamptz valid_from
        timestamptz valid_to
    }

    device_config {
        bigserial   config_id PK
        bigint      board_id FK
        bigint      version
        jsonb       config_json
        boolean     accepted
        timestamptz pushed_at
        timestamptz acked_at
    }

    sensor_reading {
        bigserial   reading_id PK
        bigint      sensor_id FK
        bigint      region_id FK
        bigint      config_version
        double      value
        boolean     valid
        int         uptime_s
        timestamptz recorded_at
    }

    sensor_chip {
        bigserial sensor_chip_id PK
        varchar   name UK
        text      description
    }

    sensor_chip_address {
        bigserial sensor_chip_address_id PK
        bigint    sensor_chip_id FK
        int       i2c_address
        boolean   is_default
        varchar   addr_config
    }

    sensor_chip_type {
        bigint sensor_chip_id FK
        bigint sensor_type_id FK
    }

    leaflab_user {
        bigserial   leaflab_user_id PK
        text        oidc_sub UK
        text        preferred_username
        text        email
        text        display_name
        text        time_zone
        boolean     setup_agent_changes_enabled
        boolean     email_verified
        timestamptz created_at
        timestamptz last_seen_at
    }

    board_owner_history {
        bigserial   board_owner_history_id PK
        bigint      board_id FK
        bigint      leaflab_user_id FK
        timestamptz valid_from
        timestamptz valid_to
    }

    board_share {
        bigserial   board_share_id PK
        bigint      board_id FK
        bigint      recipient_leaflab_user_id FK
        bigint      board_owner_history_id FK
        timestamptz valid_from
        timestamptz valid_to
        bigint      created_by_leaflab_user_id FK
        bigint      ended_by_leaflab_user_id FK
    }

    household {
        bigserial   household_id PK
        bigint      created_by_leaflab_user_id FK
        timestamptz valid_from
        timestamptz valid_to
        bigint      ended_by_leaflab_user_id FK
    }

    household_membership {
        bigserial   household_membership_id PK
        bigint      household_id FK
        bigint      leaflab_user_id FK
        boolean     is_manager
        timestamptz valid_from
        timestamptz valid_to
        bigint      created_by_leaflab_user_id FK
        bigint      ended_by_leaflab_user_id FK
    }

    household_invitation {
        bigserial   household_invitation_id PK
        bigint      household_id FK
        bigint      invitee_leaflab_user_id FK
        bigint      created_by_leaflab_user_id FK
        timestamptz valid_from
        timestamptz valid_to
        bigint      ended_by_leaflab_user_id FK
        text        outcome
    }

    household_share {
        bigserial   household_share_id PK
        bigint      household_id FK
        bigint      board_id FK
        bigint      board_owner_history_id FK
        bigint      region_id FK
        timestamptz valid_from
        timestamptz valid_to
        bigint      created_by_leaflab_user_id FK
        bigint      ended_by_leaflab_user_id FK
    }

    support_access {
        bigserial   support_access_id PK
        bigint      admin_leaflab_user_id FK
        bigint      target_leaflab_user_id FK
        text        reason
        timestamptz started_at
        timestamptz expires_at
    }

    support_access_end {
        bigserial   support_access_end_id PK
        bigint      support_access_id FK
        timestamptz ended_at
    }

    support_access_view {
        bigserial   support_access_view_id PK
        bigint      support_access_id FK
        text        view_kind
        bigint      item_id
        text        name
        timestamptz viewed_at
    }

    support_trail_opened {
        bigint      target_leaflab_user_id PK
        timestamptz opened_at
    }

    board_region_history {
        bigserial   history_id PK
        bigint      board_id FK
        bigint      region_id FK
        timestamptz valid_from
        timestamptz valid_to
    }

    leaflab_user_role {
        bigserial   leaflab_user_role_id PK
        bigint      leaflab_user_id FK
        text        role
        timestamptz valid_from
        timestamptz valid_to
    }

    enrolment_code {
        bigserial   enrolment_code_id PK
        text        code_hash
        text        kind
        bigint      issuer_leaflab_user_id FK
        bigint      board_id FK
        timestamptz issued_at
        timestamptz expires_at
        int         failed_attempts
        timestamptz consumed_at
        timestamptz invalidated_at
    }

    device_credential {
        bigserial   device_credential_id PK
        bigint      board_id FK
        text        credential_hash
        text        pending_hash "replacement awaiting first use"
        timestamptz valid_from
        timestamptz valid_to
    }

    firmware_offer {
        bigserial   firmware_offer_id PK
        bigint      board_id FK
        text        channel
        bigint      build_number
        text        image_sha256
        bigint      size_bytes
        text        download_location
        bigint      queued_by_leaflab_user_id FK
        timestamptz queued_at
        timestamptz superseded_at
    }

    board_firmware_report {
        bigserial   board_firmware_report_id PK
        bigint      board_id FK
        timestamptz reported_at
        bigint      running_build
        text        hardware_target
        text        trust_anchor_marker
        bigint      anti_rollback_mark
        boolean     dev_ota
        text        last_update_result
        text        last_update_reason
        text        login_kind
        timestamptz last_connect_at
    }

    board            ||--o{ sensor               : "hosts"
    sensor_type      ||--o{ sensor               : "classifies"
    region           |o--o{ sensor               : "current placement"
    region           |o--o{ region               : "parent of"
    sensor           ||--o{ sensor_name_history   : "name history"
    sensor           ||--o{ sensor_hw_history    : "wiring history"
    board            ||--o{ sensor_change         : "submitted changes"
    leaflab_user     ||--o{ sensor_change         : "submits"
    board            ||--o{ board_change_log     : "recorded changes"
    leaflab_user     ||--o{ board_change_log     : "makes"
    sensor           ||--o{ sensor_measure_history : "unit and type history"
    sensor           ||--o{ sensor_region_history: "location history"
    region           ||--o{ sensor_region_history: "hosts"
    sensor           ||--o{ sensor_reading       : "produces"
    board            ||--o{ device_config        : "configured by"
    sensor_chip      ||--o{ sensor_chip_address  : "known addresses"
    sensor_chip      ||--o{ sensor_chip_type     : "produces"
    sensor_type      ||--o{ sensor_chip_type     : "produced by"
    board            ||--o{ board_owner_history  : "ownership history"
    leaflab_user     ||--o{ board_owner_history  : "owns"
    board            ||--o{ board_share          : "granted shares"
    board_owner_history ||--o{ board_share       : "made under"
    leaflab_user     ||--o{ board_share          : "receives"
    leaflab_user     ||--o{ household            : "manages"
    household        ||--o{ household_membership : "has members"
    leaflab_user     ||--o{ household_membership : "belongs to"
    household        ||--o{ household_invitation : "invites to"
    leaflab_user     ||--o{ household_invitation : "is invited"
    household        ||--o{ household_share        : "is granted"
    board            ||--o{ household_share        : "granted to a household"
    board_owner_history ||--o{ household_share     : "made under"
    region           ||--o{ household_share        : "granted to a household"
    leaflab_user     ||--o{ household_share        : "creates"
    leaflab_user     ||--o{ support_access       : "admin opens"
    leaflab_user     ||--o{ support_access       : "target of"
    support_access   ||--o| support_access_end   : "ended by"
    support_access   ||--o{ support_access_view  : "records"
    leaflab_user     ||--o| support_trail_opened : "opens own trail"
    leaflab_user     |o--o{ region               : "current owner"
    leaflab_user     ||--o{ leaflab_user_role    : "role grant history"
    board            |o--o{ region               : "recorded region"
    board            ||--o{ board_region_history : "recorded-region history"
    region           ||--o{ board_region_history : "records"
    region           ||--o{ region_parent_history: "parent history"
    region           |o--o{ region_parent_history: "parent of (history)"
    leaflab_user     ||--o{ enrolment_code       : "issues"
    board            |o--o{ enrolment_code       : "re-pair target"
    board            ||--o{ device_credential    : "credential history"
    board            ||--o{ firmware_offer       : "offered"
    leaflab_user     ||--o{ firmware_offer       : "queues"
    board            ||--o{ board_firmware_report: "reports"
```

Ownership (`leaflab_user`, `board_owner_history`, and the `owner_leaflab_user_id`
references on `region` and `plant`) is created in M1 but written by nothing
but interactive sign-in — no row exists in any of these until FR2/C25 land.
`plant` is omitted from the diagram above along with `plant_type` (existing
gap, reconciled in M4 per `leaflab/product/03-roadmap.md`), but it gains the
same nullable `owner_leaflab_user_id FK` as `region`. From M3, the
region-lifecycle API (`CreateRegion`) is the second writer of one of these:
it sets `region.owner_leaflab_user_id` to the creating user at creation
(FR1 — a new region is never ownerless). `region.owner_leaflab_user_id` is
a plain current-value column with no history table: no M3 capability
transfers a region, and re-parenting never touches it. Pre-M3 regions keep
a NULL owner (no caller may write them).

`board.name` is a plain current-value column, not a history table, by
design (FR3, migration 016) -- board name is not an attribution dimension
for any reading, matching `region.name`'s precedent under LB6. `NULL` means
"no name set, display `device_id`"; non-empty is enforced in the API layer,
not by a check constraint.

Migration 017 adds the region hierarchy history and board recorded-region
bookkeeping. `region_parent_history` (FR1) is SCD2 with one open row per
region at all times -- migration 017 backfills exactly one open row per
pre-existing region from its current `region.parent_region_id`. Unlike the
other SCD2 tables, where "unset" is the *absence* of an open row, a region's
top-level-ness must be a recorded state, so `parent_region_id` is nullable
and `NULL` on an open row means "top-level region" -- ancestor walks
terminate on a row, never on a missing one. `board.region_id` (nullable
mirror column) plus `board_region_history` records which region a board sits
in; both are bookkeeping only and never affect reading attribution (FR10) --
readings snapshot `sensor.region_id`, never the board's.

`leaflab_user.time_zone` (migration 024) stores an optional IANA time zone
name per user (`NULL` means unset / UTC). There is no deployment-wide time
zone setting or environment variable.

`leaflab_user.setup_agent_changes_enabled` (migration 042) is the per-user
setup-agent change setting, `FALSE` by default for existing and new users.
Only the signed-in user can set it on `/settings`; `leaflab-api` reads it on
every check via `setupAgentChangesAllowed`.

`board_share` (migration 044) is an SCD2 grant of a board from the ownership
period it was made under (`board_owner_history_id`) to one recipient user.
Ended shares keep their closed row; closing the ownership period ends the
board's open shares in the same transaction, and no share is ever reopened.
No rows are backfilled, so after upgrade no board is visible to anyone but
its owner. `leaflab_user.email_verified` (migration 044) records whether the
user's sign-in email was verified, `FALSE` by default.

`household`, `household_membership` and `household_invitation` (migration 046)
record a household managed by its creator, its memberships and its
invitations as SCD2 rows: `valid_from` / `valid_to` are set together with
`created_by_leaflab_user_id` and `ended_by_leaflab_user_id`, and ended rows
are kept. Partial unique indexes enforce at most one open membership per user
and one open manager (the creator) per household; a household has at most one
open invitation per invitee, and a closed invitation carries its `outcome`
(`accepted`, `declined`, `cancelled` or `dissolved`). Nothing is backfilled,
so after upgrade no household exists.

`household_share` (migration 047) is an SCD2 grant of one item from its owner
to the owner's own household: exactly one of `board_id` with
`board_owner_history_id` (a board share, bound to the ownership period it was
made under, like `board_share`) or `region_id` (a location share of a region
the sharer owns) is set, checked by a table constraint. `valid_from` /
`valid_to` are set together with `created_by_leaflab_user_id` and
`ended_by_leaflab_user_id`; ended rows are kept and a later share of the same
item is a new row (partial unique indexes hold at most one open share per
item and household). Nothing is backfilled, so after upgrade nothing is shared
with any household, and a new board or location never becomes shared by
itself. Closing an ownership period ends the board's open household shares in
the same transaction (the 044 ownership-close trigger); dissolving a household
ends all of its open household shares, and a member leaving or being removed
ends the shares that member created, in the same transaction as the
membership close, so a share never revives on rejoin. Rows ended by the system
leave `ended_by_leaflab_user_id` NULL. Sharing writes nothing to readings,
placement or configuration: ingestion is unaffected. A household location share
is read through the recorded tables only: the subtree below the shared region
is walked over `region_parent_history` and readings/placement periods match a
region only while its recorded parent chain placed it inside that subtree,
never through `inferred` parent-history rows; a sensor is covered while its open
`sensor_region_history` row places it in the subtree and its board's open
`board_owner_history` row belongs to the location's owner, within that
ownership's start and the share's `valid_from`. No new columns or migration are
needed beyond 047.

`board_change_log` (migration 048) is an append-only event log of who changed
a board: one row per board write (`board_rename`, `sensor_add`,
`sensor_rewire`, `sensor_rename`, `sensor_retire`, `sensor_unretire`,
`sensor_enable`, `sensor_poll_interval`, `config_push`, `board_placement`,
`sensor_placement`) with the actor user, `actor_credential_id` when an API
token or agent made the change (no foreign key, so the record survives the
credential), the time (`changed_at`), the sensor when the change is about one,
a short `summary`, and `previous_value` / `new_value` JSONB detailed enough to
undo the change by hand. Rows are never updated or deleted (a trigger refuses
UPDATE and DELETE). Nothing is backfilled, so after upgrade a board has no
recorded changes until its next write. `previous_value` and `new_value` are
small JSON objects naming only what changed: `{"name": ...}` for a rename,
`{"region_id": ...}` for a placement (the location id, never its name),
`{"retired": ...}`, `{"enabled": ...}`, `{"poll_interval_ms": ...}`, a
sensor's wiring (`i2c_address`, `mux_path`, `chip_type`, `sensor_type`) and
`{"version": ...}` for a config push, the `device_config` row holding the
whole configuration sent. A change applied by an approved setup-agent
proposal is recorded under the approving user, who is the actor. Reads show
the last change and a recent change list, by display name only and never
email, to the board's owner and to household members through the access
rule's `board_changes` field class; friends and location-only viewers never
see it.

Audited support access (migration 045) is an append-only record of an admin
viewing another user's content. `support_access` holds the admin, target,
non-empty reason, start and 60-minute expiry; `support_access_end` is a
separate insert-only row for an early end, so no access row is ever updated.
`support_access_view` records each viewed board/sensor/location once per
access with the name it had when viewed, and `support_trail_opened` holds the
target user's last trail opening. Triggers refuse UPDATE/DELETE on
`support_access`, `support_access_end` and `support_access_view`; no FK
cascades from boards, locations or users into these rows. Nothing is
backfilled, so no support access exists after upgrade.

#### Why can't they see a shared board? (operator lookup)

A read-only query over every share row, open and ended, showing why access is
or is not active. A share is open only while both `board_share.valid_to` and
its ownership period's `board_owner_history.valid_to` are `NULL`; an unverified
email (`email_verified = FALSE`) cannot be shared with until that person signs
in on the web again. Run it in `psql` as a read-only user; it changes nothing.

```sql
-- Replace both filters with the recipient's sign-in email and board_id.
SELECT bs.board_share_id,
       bs.board_id,
       b.device_id,
       COALESCE(b.name, '') AS board_name,
       r.email AS recipient_email,
       r.email_verified,
       COALESCE(NULLIF(r.display_name, ''), NULLIF(r.preferred_username, ''), '') AS recipient_name,
       o.email AS owner_email,
       bs.valid_from,
       bs.valid_to,
       e.email AS ended_by_email,
       boh.valid_from AS ownership_from,
       boh.valid_to AS ownership_to
FROM board_share bs
JOIN board b ON b.board_id = bs.board_id
JOIN leaflab_user r ON r.leaflab_user_id = bs.recipient_leaflab_user_id
JOIN leaflab_user o ON o.leaflab_user_id = bs.created_by_leaflab_user_id
JOIN board_owner_history boh ON boh.board_owner_history_id = bs.board_owner_history_id
LEFT JOIN leaflab_user e ON e.leaflab_user_id = bs.ended_by_leaflab_user_id
WHERE r.email = 'friend@example.com'
  AND bs.board_id = 1
ORDER BY bs.valid_from DESC;
```

A household share is open only while `household_share.valid_to`, its
household's `household.valid_to`, its sharer's open `household_membership` row
and (for a board) its ownership period's `board_owner_history.valid_to` are all
`NULL`:

```sql
-- Replace the item filter with the board_id or region_id in question.
SELECT hs.household_share_id,
       hs.household_id,
       hs.board_id,
       hs.region_id,
       COALESCE(NULLIF(c.display_name, ''), NULLIF(c.preferred_username, ''), '') AS shared_by_name,
       hs.valid_from,
       hs.valid_to,
       h.valid_to AS household_ended,
       boh.valid_to AS ownership_to
FROM household_share hs
JOIN household h ON h.household_id = hs.household_id
JOIN leaflab_user c ON c.leaflab_user_id = hs.created_by_leaflab_user_id
LEFT JOIN board_owner_history boh ON boh.board_owner_history_id = hs.board_owner_history_id
WHERE hs.board_id = 1
ORDER BY hs.valid_from DESC;
```

`leaflab_user_role` (FR10, migration 016) is leaflab-local role storage --
it is never read from OIDC `realm_access.roles`. It is SCD2-shaped like
`board_owner_history`: granting, revoking, and re-granting a role preserves
the closed row rather than erasing the fact that it was once granted. After
migration 016 runs, exactly one `leaflab_user` row (the one with the
lowest `leaflab_user_id`, if any exist at migration time) holds an open
`'admin'` grant, so FR10's "at least one admin, no UI action needed"
invariant holds without further setup; the zero-users case is bootstrapped
separately on first sign-in.

The zero-users bootstrap lives in `leaflab-ui`'s `upsertLeafLabUser`
(`handlers_auth.go`), the sign-in handler and sole writer of `leaflab_user`
(LB1) -- `leaflab-api` never creates this grant. When the upsert *creates* a
`leaflab_user` row (detected via Postgres's `xmax = 0` idiom on the `INSERT
... ON CONFLICT` `RETURNING` clause, not a separate lookup) and no open
`'admin'` grant exists for any user, the new user is granted `'admin'`.
Both checks and the grant run inside the same transaction as the
`leaflab_user` insert, serialized by a `pg_advisory_xact_lock` -- the
per-user uniqueness of `idx_leaflab_user_role_current` does nothing to stop
two *different* users racing to be first, which is what the lock is for.
The grant is one-shot: once any admin grant has ever existed (from
migration 016 or from this path), every later first-time sign-in creates an
ordinary user. See `leaflab/README.md#the-admin-role-m2` for the
by-hand `psql` snippet that moves the role to a different user.

`sensor.corrective_push_attempts` and
`sensor.corrective_push_outstanding_version` (NFR4, migration 016) back the
corrective-push retry budget. This state lives on the `sensor` row in
Postgres rather than in `leaflab-processor`'s in-memory `SensorCache`,
because the processor is `release_app(..., replicas = 1)` and routine
redeploys restart it -- an in-memory counter would hand a device that never
persists to NVS a fresh attempt budget on every deploy.
`corrective_push_outstanding_version` is `NULL` when no corrective push is
outstanding, and otherwise holds the `device_config.version` of a push
issued but not yet acked.

### Firmware Releases and USB Flash Sets

`firmware_release` holds LeafLab's imported production builds. A release imported
from App Registry with a USB flash set records its `chip` and `flash_size` on the
release row and one `firmware_release_flash_part` row per part (`name` one of
`bootloader`, `partitions`, `otadata`, `app`; `part_offset`; `size`; `sha256`;
`object_key` into LeafLab's own chunk of the firmware bucket).

- Rows are immutable: `firmware_release` only allows one withdrawal, and
  `firmware_release_flash_part` has no update or delete path. A release is
  recorded together with its complete set in one transaction, so a partial set
  never lands.
- The `app` part's digest must equal the release's signed `payload_sha256`.
- A release imported before migration 039, or recorded without a flash set,
  keeps `chip` and `flash_size` empty and has no part rows. It is usable over
  the air only and is never backfilled.

### Sensor rename uniqueness (FR4, #1770)

`RenameSensor` (`leaflab/api/repository.go`) extends the existing
`sensor_name_history` SCD2 table -- no new table -- and, in the same
transaction, syncs `sensor.name` and resets the NFR4 counters
(`corrective_push_attempts = 0`, `corrective_push_outstanding_version =
NULL`).

FR4 requires no uniqueness enforcement across sensors on a board or
across boards. `sensor` has carried `UNIQUE (board_id, name)` since
`001_initial_schema.up.sql`, predating this milestone, for a different
reason: it is what makes `leaflab-processor`'s `UpsertSensor`
hardware-address-less name-based fallback (`leaflab/processor/
repository.go`, `ON CONFLICT (board_id, name) DO UPDATE`) idempotent
across a board re-flash -- without it, a board with no tracked I2C
hardware address would fork into a duplicate `sensor` row (and a forked
reading history) on every reboot. That fallback path lives in
`leaflab/processor/`, outside this task's scope, and dropping or relaxing
the constraint would either break its `ON CONFLICT` clause outright
(Postgres rejects an `ON CONFLICT` target with no matching unique index)
or require replacing it with a race-prone select-then-write.

Resolution: the constraint stays. `RenameSensor` maps the one Postgres
`23505` this can trigger -- renaming a sensor to a name another sensor on
the *same* board already holds -- to a sentinel error
(`repository.ErrSensorNameConflict`), which `server.go`'s `RenameSensor`
RPC surfaces as `codes.FailedPrecondition`, never a raw 500 and never a
silent no-op. Every other rename (a new name, a name matching a sensor on
a *different* board, or a name matching a sensor on the same board that
was itself renamed away in the same request sequence) succeeds with no
uniqueness check at all, which is the case FR4's requirement is actually
guarding against in practice.

---

## Desired Sensor State and Retirement

Migrations 031 and 032 (032 drops hardware-address uniqueness). What the owner wants is stored apart from what the board last
accepted (`device_config`).

| Table / column | Meaning |
|---|---|
| `sensor_desired_change` | One SCD2 row per owner change to one field (`name`, `wiring`, `enabled`, `poll_interval`, or `add` for a sensor not yet reported). The open row is the wanted value; a rejection other than `stale_version` closes it. |
| `sensor_retirement_history` | SCD2; a sensor is retired while it has an open row. |
| `sensor.holds_name` | `FALSE` once a sensor is displaced from its name or hardware position, or retired. Name uniqueness per board applies only to holders. |
| `sensor_report_absence_history` | SCD2 (migration 038); a sensor is missing from its board's most recent sensor report while it has an open row. `leaflab-processor` writes it on every manifest. |

A sensor is **retired** while retired, otherwise **inactive** while missing from
the last report, otherwise **active** (so every unretired sensor is active until
a report leaves it out). API and MCP sensor listings return all three with the
state and the time of the latest reading; data queries and exports never filter
on it. The one exception is ownership: a sensor retired before a caller's ownership
of its board began is hidden from that caller in queries and exports.

---

## Sensor Change Records

`sensor_change` holds one row per submitted add or rewire. It is an event log,
not SCD2: the status (waiting, rejected, accepted but not reported, configured
with no readings, live) is derived from `accepted`, `reported_at` and
`first_reading_at`, never stored. `sensor_desired_change.sensor_change_id`
points at the submission a wanted value came from. Go types are in
`leaflab/sensorchange`.

A change is superseded once a later change names one of its sensors, or, while
unanswered, none of its wanted values is open; a rejected change never is.

leaflab-api records the submission. leaflab-processor records the rest:
`desiredstate` stamps the answer (`stale_version` stamps nothing), a manifest
reporting every sensor as requested stamps `reported_at` and fills in
`sensor_id`s, and `first_reading_at` is set once each sensor has been read at or
after `reported_at`.
`first_sent_version` and `last_sent_version` follow those values, and `mux_path`
has the shape of `sensor.mux_path`.

`enrolment_code.enrolled_board_id` is the board that used a code (NULL until
used, and for codes used before the column existed).

---

## Sensor Identity Through Time

`sensor` is a stable anchor — its `sensor_id` never changes even when the
sensor is renamed, moved, or temporarily removed from a config.

```mermaid
flowchart TD
    A[board connects\nmanifest published] --> B{rename waiting\non the board?}
    B -- yes --> S[that sensor]
    B -- no --> C{same name, chip type\nand measurement?}
    C -- yes --> S
    C -- no --> D{same hardware position,\nchip type and measurement?}
    D -- yes --> S
    D -- no --> E[new sensor]
    S --> F[take reported name and wiring,\nother holder of the name releases it]
    E --> F
    F --> G[sensor_name_history and\nsensor_hw_history]
```

`processor/identity.go` runs each question over the whole manifest before the
next. A sensor matched by name may be retired or inactive: it is that sensor
again, with its history. Retirement ends on a report only once the board has
accepted a config sent since; adding the sensor (a whole-board push) ends it
at once. A sensor displaced from a name or position (`holds_name = FALSE`) keeps both
and its history but is left out of outbound configs.

---

## Config Push & Sensor Placement

```mermaid
sequenceDiagram
    participant API
    participant MQTT
    participant Device
    participant Processor
    participant DB

    API->>MQTT: publish DeviceConfig (proto)
    MQTT->>Device: leaflab/<id>/config
    Device->>Device: ConfigApplier.Apply()\ninstantiate/destroy sensors\nsave to NVS
    Device->>MQTT: publish DeviceManifest (updated names)
    Device->>MQTT: publish DeviceConfigAck (accepted=true)
    MQTT->>Processor: leaflab.<id>.config
    Processor->>DB: UpsertDeviceConfig (JSONB)
    MQTT->>Processor: leaflab.<id>.manifest
    Processor->>DB: UpsertSensors (whole manifest)
    MQTT->>Processor: leaflab.<id>.config.ack
    Processor->>DB: AckDeviceConfig (accepted=true)
    Processor->>Processor: cache.SetConfigVersion(device, version)
```

**Placement is written only by `PlaceSensor` (FR7, NFR4).**
`leaflab/api/repository.go`'s `PlaceSensor` is the sole writer of
`sensor.region_id` and `sensor_region_history`: an ordinary Postgres
transaction (SCD2 close-and-open plus the mirror update), never gated on
the board being online or acknowledging anything (LB2), owner-authorized
(NFR2), and idempotent — re-placing a sensor in the region it already
occupies writes no history row. `SensorConfig.region_id` stays on the wire
but the device ignores it (NFR3, `firmware/proto/config.proto`) and the
processor's config-ack handler never writes placement from it: a push or
ack carrying any region value leaves placement history untouched. A
placement change therefore takes effect for subsequent readings with no
device round trip — see Reading Write Path below.

**One composer builds every outbound config.** `leaflab-api`'s
`PushDeviceConfig` and `leaflab-processor`'s automatic sends both use
`configcompose.Compose`. It starts from the `sensor` inventory and the last
accepted config, applies the owner's open changes (`sensor_desired_change`,
one row per field, so a later rename never discards a waiting rewire) and
leaves out retired sensors. It never emits two sensors with one name or two
claiming the same hardware for the same measurement: the one delivering
readings is kept, then the one with the newest waiting change. A push records
only the fields that differ from what would be sent without it, and is refused
(`FailedPrecondition`) if one of them cannot be carried.

`configcompose.Holds` is the one rule for whether a sensor holds its name,
position and capacity: delivering readings (judged as of when the board was
last heard) or with a change waiting. A stored row alone holds nothing.

An accepted ack stamps the changes the version carried. A rejection closes
them, except `stale_version`, which rejects a version number, not a change.

`device_config.version` is allocated by `desiredstate.InsertConfig` for both
services: the database clock in Unix milliseconds, so it clears whatever an
earlier database or environment left in the board's flash. A `stale_version`
answer makes the processor re-issue the wanted config, a bounded number of
times (`MQTT.md` "Config versions").

### Adding, rewiring and resending

`AddSensorChip` and `RewireChip` save the change and its wanted values in one
transaction and publish the composed config. A publish failure still accepts the
change. A rewire moves every sensor on the chip; one the board has not reported
is re-added at the new position, replacing its waiting add.

A config the board missed is sent again on its connect-time firmware report and,
while a change or retirement is unanswered and the board was heard from in the last 10
minutes, every minute by `leaflab-processor` (`processor/resend.go`). The
config is composed afresh each time, so replaced wiring is never sent again.

### Retiring a sensor

`RetireSensor` (owner only) opens a `sensor_retirement_history` row, releases the
sensor's name, position and capacity, and records and publishes a config without
it in the same call, an empty one if it was the last sensor. Readings are kept.
While no config sent since the retirement has been answered,
`leaflab-processor` sends it again every minute to an online board. Adding the
sensor again under its name ends the retirement.

### Consent to retire

A change needing the name, hardware position or capacity (16 sensors) of a
sensor that holds nothing applies only if the request lists that sensor in
`retire_sensor_ids` (`PushDeviceConfig`, `RenameSensor`). Otherwise nothing is
saved or sent, and the `FAILED_PRECONDITION` error carries a
`RetireConsentRequired` detail listing every sensor needed. Consented sensors
are retired in the same transaction as the change. A sensor that holds its name
or hardware is never offered. `configcompose.ConflictsNeedingConsent` is the one
implementation.

A push naming a delivering sensor at a quiet sensor's position means moving it
there.

---

## Reading Write Path

```mermaid
flowchart LR
    Device -->|SensorReading proto| MQTT
    MQTT -->|leaflab.id.sensor.name| Processor
    Processor --> Cache{sensor_id in\ncache?}
    Cache -- hit --> Insert
    Cache -- miss --> DB_lookup[GetSensor from DB]
    DB_lookup --> Insert
    Insert[InsertReading\nsensor_id, value, config_version stamp\nregion_id = SELECT s.region_id\nFROM sensor -- current placement\nrecorded_at = NOW] --> TimescaleDB
```

The reading's `region_id` is resolved from `sensor.region_id` inside the
same `INSERT ... SELECT` that writes the row (FR8/FR9) — the sensor's
**current** placement at insert time, not a manifest-time cached value. A
`PlaceSensor` move therefore attributes every subsequent reading to the new
region immediately; readings written before the move keep the region they
were stamped with. The `SensorCache` resolves `sensor_id` only.

---

## mux_path JSONB Format

`sensor.mux_path` and `sensor_hw_history.mux_path` store the full I2C mux
chain ordered outer → inner.  Empty array means the sensor is directly on
the root I2C bus.

```jsonc
// direct on root bus
[]

// single TCA9548A at 0x70, channel 5
[{"muxAddress": 112, "muxChannel": 5}]

// cascaded muxes: outer 0x70 ch3 → inner 0x71 ch1
[{"muxAddress": 112, "muxChannel": 3},
 {"muxAddress": 113, "muxChannel": 1}]
```

Unique constraint on `sensor`: `(board_id, i2c_address, sensor_type_id, mux_path::text)`.

---

## Config Version Stamping

Every `sensor_reading` row carries `config_version` (nullable).  This is the
`device_config.version` that was active when the reading was written, taken
from an in-memory cache pre-warmed at processor startup and updated on each
accepted `DeviceConfigAck`.

This enables queries like:

```sql
-- readings taken under a specific config
SELECT * FROM sensor_reading
WHERE sensor_id = $1 AND config_version = $2
ORDER BY recorded_at DESC;

-- latest reading per config version
SELECT config_version, MAX(recorded_at)
FROM sensor_reading WHERE sensor_id = $1
GROUP BY config_version ORDER BY 2 DESC;
```

---

## SCD2 Convention

All SCD2 (Slowly Changing Dimension Type 2) history tables follow a uniform column convention:

| Column | Type | Meaning |
|---|---|---|
| `valid_from` | `TIMESTAMPTZ NOT NULL` | When this row became the current value |
| `valid_to` | `TIMESTAMPTZ` | When it was superseded; `NULL` = still current |

A partial index on each table's entity column (`<entity>_id WHERE valid_to IS NULL`) makes "what is the current value?" queries O(1) on each history table.

SCD2 tables in this schema:

| Table | What changes |
|---|---|
| `sensor_name_history` | Sensor logical name |
| `sensor_region_history` | Sensor region assignment |
| `sensor_hw_history` | Sensor I2C address + mux path |
| `sensor_measure_history` | Sensor unit + sensor type (`sensor.unit`, `sensor.sensor_type_id`); maintained by trigger on `sensor` |
| `board_owner_history` | Board ownership (`leaflab_user_id`) |
| `leaflab_user_role` | leaflab-local role grants (e.g. `'admin'`) -- not OIDC-derived |
| `region_parent_history` | Region hierarchy position (`parent_region_id`; `NULL` = top-level) |
| `board_region_history` | Board recorded region (bookkeeping only, never attribution) |

Two "unset" representations coexist deliberately. On most of these tables an
unset value is the *absence of an open row* (`board.region_id`'s mirror
column is NULL to match). `region_parent_history` is the exception: every
region carries exactly one open row from the moment it exists (FR1), and
top-level-ness is recorded as `parent_region_id IS NULL` on that row rather
than left to a missing row.

`device_config` is NOT SCD2 — it is an append-only event log keyed by `(board_id, version)`. The view `v_board_state_history` derives a SCD2-shaped representation from it using a window function.

---

## Analytical Views

Nine plain views (prefixed `v_`) expose the schema to downstream consumers (Grafana panels, ad-hoc SQL). All join logic is in the views — consumers should not replicate it.

| View | Cardinality | Purpose |
|---|---|---|
| `v_region_path` | 1 row / region | Recursive region hierarchy with `path_ids[]`, `path_names[]`, `path_name`. **Current tree only** — the FR6 tree/drill-down view consumes it; reading roll-up uses the historical walk instead (see `v_sensor_reading_enriched`) |
| `v_sensor_current` | 1 row / sensor | Current state: name, type, chip, board, region path |
| `v_board_state_history` | 1 row / accepted config | SCD2-shaped board config history (valid_from / valid_to) |
| `v_board_state_current` | 1 row / board | Current accepted device config per board |
| `v_sensor_reading_enriched` | 1 row / reading | **Workhorse**: reading + sensor + region path as of `recorded_at` + config metadata. Region path walks `region_parent_history` at each ancestor step, so re-parenting a region does not change roll-up of pre-existing readings (FR4, migration 018) |
| `v_sensor_reading_with_plant` | 1 row / (reading × active plant) | Plant and plant_type slices; readings without plants appear with NULL plant fields |
| `v_sensor_reading_with_config_debug` | 1 row / reading | `v_sensor_reading_enriched` + full `device_config.config_json` (debug) |
| `v_sensor_last_reading` | 1 row / sensor | Each sensor's latest `recorded_at`, via a `LATERAL ... ORDER BY recorded_at DESC LIMIT 1` that uses `idx_sensor_reading_sensor_id` — O(1) per sensor instead of scanning the hypertable |
| `v_board_last_reading` | 1 row / board | `v_sensor_last_reading` rolled up to `MAX(last_reading_at)` per board. Backs `GET /boards`' `ListBoardsWithState` — do not replace with a raw `board`/`sensor`/`sensor_reading` join, which scans every reading ever recorded |

### Temporal accuracy

- **Region** is historically accurate: `sensor_reading.region_id` is snapshotted at insert, so the views join the snapshot — not the sensor's current region — and the region path (ancestor chain) is resolved by walking `region_parent_history` filtered to `valid_from <= recorded_at AND (valid_to IS NULL OR valid_to > recorded_at)` at each step. Re-parenting a region never changes the roll-up of readings recorded before the re-parent. For pre-migration-017 nested regions, migration 023 inserts closed rows with `inferred = true` from `GREATEST(child.created_at, parent.created_at)` to the original backfill's `valid_from`, so `v_sensor_reading_enriched` walks those inferred parents automatically; regions without a covering row still resolve to their snapshot region alone.
- **Config version** is historically accurate: `sensor_reading.config_version` is stamped at insert from the in-memory cache.
- **Sensor name** is the *current* name from `sensor_name_history WHERE valid_to IS NULL`. For dashboards showing live or recent data this is almost always correct; for strict point-in-time name lookups query `sensor_name_history` directly.
- **Plant** is resolved at query time: plants active in the reading's snapshot region at `recorded_at`.

### Example queries

```sql
-- Lux readings in "Room A" (or any child region) over the last 24 hours
SELECT recorded_at, value, region_path_name, sensor_name
FROM v_sensor_reading_enriched
WHERE 'Room A' = ANY(region_path_names)
  AND sensor_type_name = 'illuminance'
  AND recorded_at > NOW() - INTERVAL '24 hours'
ORDER BY recorded_at DESC;

-- Average temperature per plant type this week
SELECT plant_common_name, AVG(value) AS avg_temp_c
FROM v_sensor_reading_with_plant
WHERE sensor_type_name = 'temperature'
  AND recorded_at > NOW() - INTERVAL '7 days'
GROUP BY plant_common_name;

-- What config was board X running when a reading spiked?
SELECT recorded_at, value, config_version, device_config_json
FROM v_sensor_reading_with_config_debug
WHERE device_id = 'leaflab-ccdba79f5fac'
  AND value > 90000
ORDER BY recorded_at DESC;

-- Is any board behind on its latest config push?
SELECT b.device_id, b.last_seen_at, bsc.version AS active_version
FROM board b
LEFT JOIN v_board_state_current bsc ON bsc.board_id = b.board_id
WHERE bsc.version IS DISTINCT FROM (
    SELECT MAX(version) FROM device_config
    WHERE board_id = b.board_id AND accepted = TRUE
);
```
