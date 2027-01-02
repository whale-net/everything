# `leaflab-mcp`

Stateless streamable-HTTP MCP server for LeafLab. Lets an AI agent read locations, sensors, boards and readings, and configure its owner's boards, as a signed-in user without direct database access.

For configuration variables see [`ENV.md`](ENV.md). For bulk notebook downloads (CSV/Parquet) see [`../EXPORT.md`](../EXPORT.md).

## Connecting an MCP Client over HTTPS

Point your MCP client at the deployed HTTPS endpoint (default host in release metadata: `https://leaflab-mcp.whalenet.dev`, configured via `MCP_PUBLIC_URL`):

- **Transport:** Stateless streamable HTTP (no per-connection session affinity; requests can land on any replica).
- **Authentication:** `Authorization: Bearer <token>` header only. Tokens passed in URL query parameters are rejected.
- **Credential origin:** Accepts only agent (`sign_in`) credentials. Notebook (`named`) credentials and credentials without an origin tag are rejected with HTTP `403`.

## Sign-in Discovery Flow

When both `MCP_PUBLIC_URL` and `OIDC_ISSUER` are set, `leaflab-mcp` serves unauthenticated RFC 9728 protected-resource metadata at:

```
GET /.well-known/oauth-protected-resource
```

The JSON response advertises:

- `resource` — `MCP_PUBLIC_URL` (trailing slash trimmed)
- `authorization_servers` — `[OIDC_ISSUER]` (trailing slash trimmed)
- `bearer_methods_supported` — `["header"]`
- `resource_name` — `"LeafLab MCP"`

Delegated grant consent itself runs in `leaflab-ui` via `libs/go/grpcauth/grantflow` using the dedicated grant client (`GRANT_OIDC_CLIENT_ID`, `GRANT_OIDC_CLIENT_SECRET`, `GRANT_REDIRECT_URI`, `GRANT_ENCRYPTION_KEY`; see [`../ui/ENV.md`](../ui/ENV.md)). The grant client must not be the UI's own (`OIDC_CLIENT_ID`); without a separate one, agent access is unavailable under OIDC (see [`ENV.md`](ENV.md)).

## whagent-net Claim Callers

A bearer issued by whagent-net (a short-lived Claim JWT) is verified against `LEAFLAB_MCP_WHAGENT_JWKS_URL`, `LEAFLAB_MCP_WHAGENT_ISSUER` and `LEAFLAB_MCP_WHAGENT_AUDIENCE` (see [`ENV.md`](ENV.md)), then forwarded to `leaflab-api` as the credential — no grant exchange, no separate consent. Such a caller is restricted to `claimToolAllowlist` (currently the read-only location, sensor, reading, board, board-diagnosis, chip-type, sensor-change, wiring-history, board-help and multiplexer-planning tools): tools outside it are omitted from `tools/list` and refused on `tools/call` with a message to use LeafLab's pages. Change tools and enrolment or re-pair code tools are never offered. When the three variables are unset, every claim is refused. Every claim auth failure and refused claim tool call logs and traces only its cause, never the token, tool arguments or message text.

## Setup Change Tools (claim callers, gated)

When `LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED` is on, a whagent-net claim caller is offered three additional tools:

| Tool | Returns |
| --- | --- |
| `get_board_configuration` | A board's name and location, each sensor's name, chip type, I2C address, multiplexer position and location, the changes the agent can propose in plain language, and the settings that can only be changed on the board itself. A board the caller cannot see is reported as not found. |
| `propose_board_change` | Stores one proposed change (`rename_board`, `rename_sensor`, `set_board_location`, `place_sensor`, `add_sensor_chip`, `rewire_chip` or `retire_sensor`) and returns the proposal id and the LeafLab approval page link. It applies nothing: the owner approves or declines that specific change on the LeafLab page, once. LeafLab refuses the proposal when the owner's setup-agent change setting is off, and the refusal says where to allow it. |
| `get_board_change_status` | Awaiting approval, applied, waiting on board, or refused with LeafLab's reason. A pending change is never reported as applied. |

Direct write tools remain unavailable to claim callers, and no setup-change tool accepts or returns secrets, codes, firmware, ownership or credential actions. Off by default; see [`ENV.md`](ENV.md).

## Read-Only Tools

No change access is needed for these. A call naming an unknown tool fails.

Every tool that returns board data or readings covers only what the caller's owner currently owns unless the request names a shared item or sets `include_shared`. Shared content is left out by default; results say when shared content was left out and name each owner they cover. History may start at the start of that ownership: readings and sensor history from before the owner took a board over are not returned.

### Readings and locations

These call `leaflab-api` with the grant token and see only the boards the grant's user owns.

| Tool | Purpose | Key behavior |
| --- | --- | --- |
| `find_locations` | Search locations via `GetRegionTree` | Returns `id`, `full_path`, `owner_display_name` (never email or `oidc_sub`) and `access_level`; `include_shared` adds household-shared locations and the owner's sensors placed in them. |
| `find_sensors` | Search sensors via `ListSensors` | Current placement only, including descendant locations. Returns active, inactive and retired sensors with `state` and `last_heard_at`. |
| `reading_summary` | Summarize readings via `QueryReadings` | Returns highest, lowest, and average in one call with unit, timestamp & sensor of extremum, resolved start/end/zone, and no-data/excluded/inferred-placement notes. |
| `reading_series` | Fetch time-series points via `QueryReadings` | Default `max_points=200`, max `1000` (refuses `>1000`). Covers the whole range and reports bucket width and excluded count. |

Period resolution uses the fallback chain: explicit request zone → user's saved zone (`GetUserSettings`) → `UTC`.

### Boards, sensor changes and enrolment codes

These call `leaflab-api` with the agent's own credential, so they see what the owner owns by default; set `include_shared` on `list_boards`, `find_locations`, `find_sensors`, `reading_summary` and `reading_series` to also cover what others shared with the owner: friend board shares (view-only), and household board shares (view-only or help-run) and household location shares (view-only, with the owner's locations beneath the shared one and the owner's sensors currently placed in them). Without it a left-out answer says shared content exists, and a user who owns nothing matching is offered shared content. Results name each owner they include and whether the caller can view or change it. A shared location shows only the owner's readings taken there.

Naming a shared board by id (`get_board`, `diagnose_board`, `plan_mux_wiring`) answers with its owner and access level; `get_board_configuration` answers for a shared board the caller helps run but names no owner, as the setup-agent path carries no ownership field. A household member may change a board shared help-run through the same write tools as their own; an action that stays with the owner is refused with a message saying it belongs to the owner. No agent tool creates or changes a household or a share.

| Tool | Returns |
| --- | --- |
| `list_boards` | Your boards, whether each is online, reporting state and location; set `include_shared` to also list shared boards. |
| `list_shares` | What is shared with you and what you have shared, both ways: friend board shares and household board and location shares, with owner or recipient names, view or help-run, and since when. |
| `get_board` | One board's sensors, including inactive and retired: name, chip type, I2C address, mux position, location, state, last heard, disabled. |
| `list_chip_types` | Chips that can be added, with measurements and known addresses. |
| `list_sensor_changes` | A board's submitted adds and rewires with time, status and reason. |
| `get_sensor_change` | One change by `change_id`. |
| `get_sensor_wiring_history` | A sensor's past and current wiring. |
| `get_enrolment_code_status` | Whether a code you issued is unused, expired, locked out or used, and by which board. |
| `diagnose_board` | One board's online state, last heard from, running build, latest update result and reason, each sensor's state and last reading time, and pending or refused changes with reasons; a fact LeafLab has not recorded is marked unavailable. LeafLab records no board type, so the agent asks the user which board they have. |
| `plan_mux_wiring` | Plan multiplexer wiring for parts to add around one board's current configuration: multiplexer connections and address, a channel or main bus for every sensor with no two reachable together sharing an address, the mux position to configure, any sensor that would move or be retired and what happens to its reading history, and why a set cannot be fitted. Says to unplug first; a part with no wiring entry gets no pin assignments. |

I2C addresses are given as numbers, with a hex form alongside in results.

### Board help

These read LeafLab's built-in board knowledge and call no user data.

| Tool | Returns |
| --- | --- |
| `list_board_types` | Supported board types and their names. |
| `get_board_description` | One board's identifying features, pins, button/LED behaviour, modes, flashing, provisioning, first reading, wiring and troubleshooting, optionally one section. An unsupported type is reported as unsupported. |
| `get_wiring` | The pin-by-pin wiring table for one sensor or part on one board type, matching part-name aliases such as SHT31-D. A part with no entry says LeafLab has no wiring and assigns no pins; a multiplexer layout request is sent to `plan_mux_wiring`, and refused as cannot yet plan one with no layout proposed when that tool is not available. |
| `troubleshoot_board` | The cause and next step for a symptom on one board type. |

## Change Access

An agent credential is read-only unless its owner allows changes on `leaflab-ui`'s `/agents` page; no token or agent can grant it. `leaflab-mcp` reads it on every request (`CallerIdentity.HasChangeAccess`), and `leaflab-api` refuses a write by a credential without it. Withdrawing it applies to the next call.

### Write tools

Register every tool that changes anything with `AddWriteTool` (`write.go`), never `mcp.AddTool`:

- Without change access the call fails and the handler never runs, even for owners and admins.
- With it, the handler's `leaflab-api` calls carry the agent's own credential instead of the grant token, so the API checks its change access and its owner's rights. Reads keep the grant token.
- Only board, sensor and location configuration RPCs (`ConfigurationRPCs`) can be registered; anything else, including firmware, owner and credential actions, panics at startup.
- A household member's write tools reach a board shared with their household for help-run, named by its id; the board stays its owner's. Release, re-pair, firmware, sharing and the owner's own locations stay with the owner and are refused with a message saying the action belongs to the owner. Tool descriptions tell the agent to say whose item it is and ask the user before changing anything.

Each write tool makes one `leaflab-api` call, so effects, refusals and reasons are the API's. A refusal for retiring sensors lists the ids to resubmit in `retire_sensor_ids`. `parity_test.go` fails if these tools and `apitoken.CredentialWrites` (less the firmware `RequestDevUpload` and `QueueDevOffer`) differ.

| Tool | RPC |
| --- | --- |
| `add_sensor_chip` | `AddSensorChip` (returns `change_id`) |
| `rewire_chip` | `RewireChip` (returns `change_id`) |
| `push_device_config` | `PushDeviceConfig` |
| `rename_board` | `RenameBoard` |
| `set_board_region` | `SetBoardRegion` |
| `rename_sensor` | `RenameSensor` |
| `retire_sensor` | `RetireSensor` |
| `place_sensor` | `PlaceSensor` |
| `create_location` | `CreateRegion` |
| `rename_location` | `RenameRegion` |
| `move_location` | `ReparentRegion` |
| `create_enrolment_code` | `CreateEnrolmentCode` |
| `create_repair_code` | `CreateRepairCode` |

Enrolment and re-pair codes are returned once, in the tool result only; never log or trace them.

A caller with no current consent (including one whose grant predates the separate grant client) gets a 401 saying to consent again in the web UI.

## Support Access

Support access is available in the web UI only. An admin starts and ends it on the LeafLab web UI, and only the web UI's own sign-in lets the admin view another user's content view-only. No agent tool offers, starts, ends or gains access through support access: agent credentials, API tokens, notebook credentials and export credentials never carry it, the MCP server sends no support-access metadata, and every tool answers as if no support access existed. For the local Tilt verification path (declared dev web client, psql admin grant, dev user cookie and smoke script) see [`../SUPPORT-ACCESS.md`](../SUPPORT-ACCESS.md).

## Revoking Credentials

Signed-in users can view and revoke their own agent (`sign_in`) credentials in `leaflab-ui` at **`/agents`**. Revoking a credential immediately rejects its next call while leaving other credentials working.

## `leaflab-mcp` vs `leaflab-data`

Use `leaflab-mcp` for user-facing questions about readings. Use the `leaflab-data` Postgres MCP plugin only for restricted SQL exploration against the database.

| | `leaflab-mcp` | `leaflab-data` |
| --- | --- | --- |
| **Audience** | End users and user-delegated agents | Developers / operators debugging data |
| **Access path** | HTTPS → `leaflab-api` gRPC | Restricted SQL straight to PostgreSQL (`--access-mode=restricted`) |
| **Identity** | Signed-in user via `sign_in` Bearer token | Database connection URI (`LEAFLAB_DEV_DATABASE_URI` / `LEAFLAB_PROD_DATABASE_URI` or local tilt default) |
| **Safety guarantees** | Writes only with owner-granted change access, no write RPCs allowed for grant client, no email/`oidc_sub` exposed, OTLP tool-call spans | Read-only DB role/access mode; sees raw schema tables |
| **Configuration** | [`ENV.md`](ENV.md) | [`../ENV.md`](../ENV.md) |
