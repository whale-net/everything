# LeafLab UI

HTMX/templ web app for LeafLab (M1). Signs a user in via OIDC (FR1), keeps
them signed in across visits with a server-side session (FR3), resolves
them to a local `leaflab_user` row on interactive sign-in (FR2), and calls
`leaflab-api` on their behalf, forwarding the signed-in user's own access
token (NFR2). Structural pattern mirrors `manmanv2/ui/` and
`tools/app_registry/ui/` (`main.go`, `pages/`, `components/`,
`templ_render.go`, the `templ_library` Bazel macro).

## Layout

```
leaflab/ui/
  main.go            # config (env vars only), App wiring, HTTP server, graceful shutdown
  grpc_client.go      # typed leaflab-api client forwarding the user's own token
  templ_render.go      # wraps a templ.Component in libs/go/htmxbase's layout
  handlers_home.go      # the "/" landing page
  handlers_sharing.go   # /sharing page, board Share action, withdraw and remove handlers
  handlers_household.go # /household page, household create/invite/remove/cancel/leave/respond handlers
  handlers_browser_flash.go # /flash page, self-hosted assets and JSON/bytes endpoints
  handlers_setup_help.go # /help/setup conversation page and turn endpoints
  handlers_setup_proposals.go # /help/setup/changes approval page and decision endpoints
  components/               # shared chrome (Layout — thin wrapper around libs/go/htmxui's Shell/UserMenu)
  pages/                      # screen-level templ components — see "Screens" below
```

## Model assets (/models/assets)

Every file the `/models` pages load is served by LeafLab itself from
`GET /models/assets/{version}/{name}` (signed-in users only, identical bytes
for every user). The `leaflab/ui/modelassets` package is the single registry:
daisyUI, the htmxUI theme overrides, the first-party theme script, and every
default STL from `//leaflab/models`. The version in the URL is a hash of all
asset names and bytes; an unknown or stale version is a 404 with
`Cache-Control: no-store` (never a fallback to current content), so an old
page cannot mix old and new assets. Current-version assets are immutable and
cacheable for a year. STLs are served as `model/stl` attachments,
`leaflab-<id>.stl`.

The pages render in the same `htmxui.Shell` chrome as every other page
(`components.SelfHostedLayout`), but their CSP blocks the CDN Tailwind runtime
the other pages use. `tailwind.css` is therefore compiled at build time by
`//tools/tailwind` from the class names in the models templates, the shared
chrome and the page scripts. When another file starts carrying classes for
these pages, add it to `:tailwind_css` in `modelassets/BUILD.bazel`; a pages
test fails on any class no served stylesheet defines.

## Upgrading three.js

`THREE_VERSION` in `MODULE.bazel` pins the vendored three.js build, its
`STLLoader.js`/`OrbitControls.js` modules and the licence text; update the
version and every sha256 together. The build rewrites the bare `from 'three'`
import in both modules to `./three.module.min.js` and fails if that specifier
is missing, and `modelassets` refuses assets that do not match the pinned
version. The third-party licence manifest (`modelassets/licences.go`) lists the
components the models pages load and drives `/models/licences`. The pinned
OpenSCAD browser engine (`OPENSCAD_VERSION` in `MODULE.bazel`, the
`openscad_web_wasm` http_archive) is served unmodified as `openscad.js` and
`openscad.wasm` under the `openscad-engine` component; its licence texts,
source links and library list are recorded in
`modelassets/engine_libraries.json` and `modelassets/engine_licences/`.

## Interactive 3D viewer

`GET /models/{id}` loads the first-party ES modules
`modelassets/model_viewer.js` (`mountViewer(element, deps?)` returns
`{load(urlOrBytes), resetView(), dispose()}`) and `model_customize.js` on the
detail page. The viewer fetches the page's default STL, validates it with three.js
`STLLoader`, and renders it with `OrbitControls` (orbit, zoom, pan, Reset view)
in the `#model-viewer` mount, showing the overall size in millimetres as page
text. Three.js and its loaders are imported dynamically so a module failure
leaves the server-rendered Download STL link and fallback message usable. No
WebAssembly, worker or OpenSCAD request is made by the page itself. The
detail page and the `openscad_worker.js` response allow
`'wasm-unsafe-eval'`; `/models` and `/models/licences` keep the stricter
policy. `modelassets/repro` is the manual headless-Chrome harness for the
viewer scenarios (`normal`, `no-webgl`, `module-load-fail`, `stale-version`,
`switch-while-loading`, `phone-width`).

`model_scene.js` holds the look shared by the viewer and the list thumbnails:
neutral lights with the key light on the camera, one mid-tone part colour that
reads on every theme, edge outlines, and framing that fits the part to the
view. The viewer adds a 10 mm grid under the part. Only the background and grid
follow the theme.

## Model list thumbnails

`GET /models` loads `modelassets/model_gallery.js` (`mountGallery(root, deps?)`
returns `{ready, dispose()}`). Each card carries a 4:3 `<canvas>` backed by the
card's STL and a server-rendered text placeholder, so the list is complete
without JavaScript. The gallery observes cards with `IntersectionObserver`,
renders visible models one at a time through a single shared
`WebGLRenderer` on one offscreen canvas, and copies each frame into the card's
2D canvas, caching parsed geometry per model id. A failing three.js import or
unavailable WebGL hides every thumbnail and leaves the text cards usable; an
STL fetch or parse failure hides only that card's thumbnail. `pagehide`
disposes the renderer and cached geometry.

## Customized render worker

Each model also ships a `<id>.scad.json` script bundle (main script, its
dependency sources under their relative paths, and its parameter
declarations) under the versioned asset path. `model_renderer.js`
(`createRenderer({modelId, assetBase, onState, workerFactory?})` returning
`{render(values), cancel(), dispose()}`) runs at most one render worker at a
time: a new render terminates the running worker and stale generations are
dropped. `openscad_worker.js` loads the sibling `openscad.js`/`openscad.wasm`
engine, re-validates every parameter against the bundle before building
`-Dname=value` arguments from the numbers, renders with a fresh engine
instance (`--export-format=stl`, never lowering `$fn`), and returns the STL
bytes as a transferable. Failures report one of `download`, `outdated`,
`memory` or `script` and the renderer recovers on the next render.

`model_customize.js` (`validateValue`, `customFileName`, `mountCustomizer`)
wires the server-rendered size controls to the renderer and viewer. It
validates raw input before any render (bounds, step and plain-number syntax),
keeps download unavailable until a matching render is ready, restores the
packaged STL when every control is at its default, names customized downloads
`leaflab-<id>_<name>-<value>...stl`, and shows status/failure actions
(Cancel, Retry, Reset, Reload). Mating-part reminders appear on the controls
and beside a customized download. The engine and script bundle are first
requested on the first valid edit; values stay in the browser and no server
route, form or storage is used.

## Screens

| Route | Page | Notes |
|-------|------|-------|
| `/` | Home | Landing page. |
| `/settings` | Settings | Signed-in user's own time zone and setup-agent change setting (off by default). Only the user can change them; the setup-agent toggle posts to `/settings/setup-agent-changes`. |
| `/boards` | Boards list | FR4, FR5 — the signed-in user's own boards and boards shared view-only with them (the UI sets `include_shared`), with reporting state and the owner's name on each shared board. |
| `/boards/{board_id}` | Board detail | `?tab=` picks the view, and each loads only its own data. Overview (default): each active sensor's latest reading with its last 7 days (`?sensors=all` adds inactive and retired ones; disabled sensors are badged), and a link to the sensor timeline; a board the caller cannot see is a 404. A shared recipient sees the overview, chart, history and dashboards with the owner named, but no edit, firmware or share controls and no location, wiring, firmware or enrolment sections; direct write posts are refused by the API. `share` (owner only, the Share tab, beside Overview, Build history and Sensor changes): the Share action — enter the recipient's exact sign-in email to share the board view-only, with one refusal message for any bad email and the single check-the-email / sign-in-on-the-web-once guidance, and a plain statement of what the friend will and will not see; a non-owner gets the overview. An offline board links to `/help/setup` while setup help is switched on and available. `sensor-history` (owner only, the "Sensor changes" tab): submitted sensor changes with their status (times in the viewer's time zone), then every sensor's wiring history, inactive and retired included; a non-owner gets the overview. `history` (owner only): firmware status and releases. `edit` (the header's Edit action): rename board and sensors, retire a sensor, recorded region, sensor placement, add a sensor chip, rewire a chip, re-pair. Owner firmware notices show on every view. M17-08 — a household member helping run a shared board gets the Edit, Build history and Sensor changes views with the change controls the API allows (rename, add/rewire/rename/retire a sensor, board and sensor placement in the owner's locations shared with the household) and none of the owner-only ones (release, re-pair code, firmware approval, flashing, Share); those direct posts show the API's "this action belongs to the owner" message, and a needed reflash tells the member to do it sitting with the owner. A board or sensor placed in a location not shared with the household shows "Placed somewhere not shared", distinct from unplaced, with no control to change it. The change log (who last changed the board and recent changes) shows to the owner and household members, never to friends or location-only viewers. The Share tab's household confirmation says members can change the board including through their agents, that people who join later can change it too, and that a view-only friend share shows less; its household option is hidden when the owner is in no household. Placing a sensor in (or beneath) a location shared with the owner's household names the household members who will see it. |
| `/sharing` | Sharing | Both directions of the signed-in user's shares. **Friend board shares**: **Shared with me** (owner name, view-only badge, since, remove) and **Shared by me** (recipient, view-only badge, since, withdraw). **Household shares** (M17-08): boards shared with the caller's household to help run and locations shared with it view-only, in both directions with who shared it, access, since and the owner's withdraw. Withdraw and remove swap their list in place after an `hx-confirm` and use only the `ListShares`/`EndBoardShare`/`EndHouseholdShare` RPCs; the UI adds no access filter. The Share action itself lives on each owned board page's Share tab and on each owned location page. |
| `POST /boards/{board_id}/share/household`, `POST /regions/{region_id}/share/household`, `POST /household-shares/{share_id}/withdraw` | (form targets) | M17-08 — share an owned board or location with the caller's household, or withdraw one household share. The household board confirmation says members can change the board (including through their agents), people who join later can also change it, and a view-only friend share shows less than the household view; the location confirmation says the share is view-only and shows only readings taken there. Hidden when the owner is in no household. Uses only the web-sign-in-only `ShareWithHousehold`/`EndHouseholdShare` RPCs; the UI adds no access filtering. |
| `/household` | Household | M17-03 — create a household; the manager invites by exact sign-in email (one refusal message for every bad-email case), sees pending invitations and cancels one, and removes members; every member sees the members by name and who manages it, and can leave. A pending invitation is shown prominently on the home page (sender, what accepting means, accept or decline) and on this page. Accepting says your own boards stay private until you share them. Every form swaps the `#household-content` fragment in place with the fresh `GetHousehold` state; the home page banner swaps itself, showing the sender and what accepting means, and says your own boards stay private until you share them after accepting. A refused invite shows the API's single message in place and keeps the typed address. Confirmations swap in place; the manager is warned before confirming that leaving dissolves the household, and the page says the household was dissolved after a manager leaves. Uses only the M17-02 web-sign-in-only household RPCs; the UI adds no access filtering. |
| `/boards/{board_id}/dashboard` | Board dashboard | Owned or shared boards (an invisible board is a 404). Charts the active sensors' readings in the range and lists active sensors with none; shared series and sensors name their owner. `?sensors=all` adds inactive sensors that have readings in the range, marked inactive; the choice survives range changes. Retired sensors are not shown here. No dashboard lists an inactive or retired sensor as having no data. |
| `/boards/{board_id}/timeline` | Sensor timeline | Owned or shared boards (an invisible board is a 404). One row per sensor, a bar and table entry per period of unchanged name, wiring and location, in the user's time zone; a shared recipient sees no wiring or location. Time retired or missing from the board's reports is a gap. Active sensors by default; `?sensors=all` adds inactive and retired ones, whose last bar ends when last heard from. |
| `/sensors/{sensor_id}/history` | Sensor reading history | FR9. Another user's sensor is a 404; readings before the sensor's owner window are not shown. Shared sensors are included (the UI sets `include_shared`) and marked with their owner's name in the chart and series picker. |
| `POST /boards/{board_id}/chips`, `POST /sensors/{sensor_id}/rewire` | (form targets) | Add or move a sensor chip; the card swaps in place, a refusal shows the API's reason, and a change that would retire quiet sensors asks once, keeping what was entered. |
| `/regions` | Regions | M3 FR6 — the caller's own region forest from `GetRegionTree` (siblings alphabetical, per-region "sensors here only" and "sensors here or below" counts), FR1 create form (name + optional parent picker, top-level default), and per-region rename/re-parent controls. M17-08 — locations shared with the caller's household are listed view-only, naming their owner. Server-rendered; no live refresh. |
| `/regions/{region_id}` | Region drill-down | M3 FR6 — one region's subtree from `GetRegionTree`, same controls. M17-08 — an owned location shows the owner's Share-with-household panel (hidden while the owner is in no household; the confirmation says the share is view-only and shows only readings taken there), and a location shared with the caller's household is view-only with its owner named and no rename or re-parent controls. A malformed, unknown or another user's region_id gets a real 404. |
| `POST /regions/create`, `POST /regions/{region_id}/rename`, `POST /regions/{region_id}/reparent` | (form targets) | M3 FR1-FR3, FR5 — POST-redirect-GET back to the submitting page; failures (including FR5's cycle rejection, surfaced as the API's own `FailedPrecondition` message) ride back as a `?error=` query parameter and render as the action-error banner. Owner authz is enforced server-side by the backing RPCs (NFR2); the pages list only the caller's own regions, so the forms offer only those. |
| `/admin/boards` | Admin ownership | FR11-FR14 — **admin-only**: lists every currently-owned board and lets an admin reassign or clear its ownership. The "Admin" nav link is hidden for a non-admin (presentation only); the real gate is `requireAdmin` on `leaflab-api`'s `ListOwnedBoards`/`ReassignBoardOwner`/`ClearBoardOwner`/`ListUsers` RPCs — a non-admin reaching this route directly gets a 403-style page (`pages.AdminForbidden`), and calling the RPCs directly (bypassing this UI) is denied server-side regardless of what this UI shows. Admin-only mistake-correction, not a self-service release action (C25 boundary) — there is no "release my board" affordance anywhere in this UI. |
| `/flash` | Browser flash | M11 — standalone page with its own self-hosted scripts, wasm and styles under a strict CSP; flashes a USB-connected board from current Chrome or Edge. See "Browser flash (/flash)" below. |
| `/models` | 3D models | M18a — every catalogue model grouped by enclosure, each group naming the hardware it holds, and within each enclosure grouped into named model families. Each part card shows a lazily rendered 3D STL thumbnail (server-rendered text placeholder without JavaScript), name, description, quantity (alternatives and wiring-dependent counts clearly marked), print orientation, supports, material and non-printed hardware or "none"; the perfboard is labelled a fit and reference model, not a part to print. Each entry links to its page. |
| `/models/{id}` | Model detail | One model's facts, server-rendered size controls, a primary Download STL action, the interactive viewer mount, and links back to the list and sibling parts of the enclosure grouped by family. The controls and status customizer render customized STLs client-side without a server route or stored state. An unknown id is a real 404 page. |
| `/help/setup` | Setup help | Signed-in setup agent conversation, reached from the menu or the flash page. Off by default (`LEAFLAB_SETUP_HELP_ENABLED`); shows a plain state when off, over the daily limit, unreachable or a turn failed, offers retry for failures and says when a limited user can try again. Warns that typed text is stored and never asks for secrets. Lists the signed-in user's pending setup-agent change proposals from LeafLab, never from model text. |
| `/help/setup/changes/{id}` | Setup change proposal | The proposing user's approval page for one stored setup-agent change proposal. Shows the exact old and new values from LeafLab's stored proposal, every sensor it would retire (with its reading history kept), and where to turn changes on when the setting is off; another user or an admin gets a 404. Approve and decline are CSRF-protected POST controls on the page only, a second click does not apply again, and a decided proposal shows its result including refusal reason and waiting on the board. |

## Browser flash (/flash)

`GET /flash` serves a standalone page whose scripts, wasm module and styles are all served by LeafLab from `/flash/assets/` under a strict Content-Security-Policy (`script-src 'self' 'wasm-unsafe-eval'`, `connect-src 'self'`). It loads no script or stylesheet from another origin.

The page's Go flow (`leaflab/browserflash`, compiled to wasm) talks to the board over the browser's Web Serial API and to LeafLab only through same-origin handlers:

| Endpoint | Purpose |
|----------|---------|
| `GET /flash/release` | Newest promoted, unwithdrawn release whose complete flash set matches the board's chip type and flash size, or why none can be installed. |
| `GET /flash/part` | One part of that release's flash set, checked against its recorded digest before anything is written. |
| `GET /flash/board` | Whether LeafLab knows the board, who owns it, and whether it holds a current owner and valid device credential. |
| `POST /flash/enrolment-code` | A fresh one-time enrolment code for the flashing user when the board cannot keep its credential; `Cache-Control: no-store`. |
| `GET /flash/checkin` | Whether the caller's board has connected running the flashed build since the write (unowned and other owners' boards always read as not reported). |

**Port problems.** When no port can be selected or opened, the page lists driver (with Silicon Labs and WCH download links), permission and port-in-use remedies.

**Leftover settings.** A settings partition holding no LeafLab data (factory or other firmware) is replaced with fresh settings; LeafLab settings are kept.

**After the write.** A verified write restarts the board and releases the port; a failed one shows the underlying serial error.

**Release requirement.** Browser flashing needs a release published with a complete USB flash set (bootloader, partitions, otadata and app, each with its digest) and promoted in that environment. A release recorded without the complete set stays over-the-air only. With no such release, or with an incompatible chip type or flash size, nothing is written and the page explains why.

**Stored sticker password.** Connecting a board reads `identity/sticker_pw` from the board (`GET` of the `sticker` wasm export, which calls `browserflash.DecideSticker`) and shows it without a release. It is shown for a board with no owner, an unowned board, or one the caller owns; for another owner, an unknown ownership, or a failed `/flash/board` check it is withheld with the reason. The password is read from the board on each connect, reload, retry and before a re-flash; a re-enrol erase clears the cached password. LeafLab keeps no copy. A shown password stays on the page through errors, retries and reconnects of the same board, with Copy and Download (a text file named for the device ID, built in the browser by `browserflash.BuildStickerFile`; no request) controls. It is cleared only when the owner ticks "I have recorded this sticker password" and confirms, or when a different board connects. While it is pending, a shared leave guard (`setLeaveGuard("sticker", on)` in `wasm/browser_flash.js`, one `beforeunload` listener) warns on leave or reload.

**Activity and progress.** Every connect and flash step shows a spinner (not for owner prompts such as the port picker), a plain-words label and a bar. Step ids and labels are defined in Go (`leaflab/browserflash/progress.go`); the wasm flows report them through a callback argument that `wasm/browser_flash.js` renders as `showActivity`. Writes and the verify pass report bytes: the adapter's `write`, `read` and `verify` take an optional `onBytes` callback, and `browserflash.writePlanSegments` scales each transfer into one run per step. Erasing has no byte count and shows an indeterminate bar. From the start of a write until it returns, the page shows "do not close, unplug or sleep" and `setLeaveGuard("write", on)` warns on leave. `setBoardControlsBusy` is the one place that disables connect, retry, mode radios and confirmation boxes while an operation runs.

**Outcomes and stalls.** Every connect or flash ends in one outcome panel (`browser-flash-outcome`) worded by Go (`browserflash.OutcomeFor`): succeeded, refused, failed or stalled, with the step, the reason, whether the board is safe to unplug (`browserflash.SafeToUnplugDuring`) and what to try. Each step that does not wait on the owner has a no-progress limit (`browserflash.StallLimit`, read by the page through `leafLabBrowserFlash.stallLimitMs`). `wasm/browser_flash.js` runs each wasm call under a watchdog (`watch`, `touchAttempt`): progress updates restart it, and a stall closes the port (`abandonPort`), bumps the adapter generation so late results cannot issue writes, and calls the Go `abandon` export so a late flow cannot overwrite the session. The retry (`browser-flash-outcome-retry`) reconnects and is the only enabled control during a stall; the sticker password stays on screen.

**Secrets stay local.** The Wi-Fi password, sticker password and device credential stay between the browser and the board: the page sends them to no LeafLab request and LeafLab neither stores nor logs them. An enrolment code is stored only as a hash and never logged. `browser_flash_secrets_test.go` runs the whole flow (new-board, routine and re-enrol) against the real handlers with a fake serial flasher and in-process API, capturing every page request and server log.

## Setup help (/help/setup)

Setup help is the signed-in user's conversation with the setup agent, backed
by `leaflab/ui/setuphelp` and whagent-net. `LEAFLAB_SETUP_HELP_ENABLED`
defaults to `false` (local Tilt sets it on); while off, the menu and
flash-page links are not shown and the page states that help is switched off.
No whagent-net call or new turn happens when help is off or the shared daily
limit is reached. Per-environment wiring, missing-dependency symptoms and the
enable gate are in [`../SETUP-HELP.md`](../SETUP-HELP.md).

| Endpoint | Purpose |
|----------|---------|
| `GET /help/setup` | The page and the user's own persisted conversation. |
| `POST /help/setup/messages` | Send a message or retry a failed turn; swaps the conversation panel. |
| `GET /help/setup/turn` | htmx poll while a turn is running; returns the conversation fragment until the turn ends. |
| `GET /help/setup/changes/{id}` | One stored change proposal's approval page (the proposing user only; others get a 404). |
| `POST /help/setup/changes/{id}/approve` | The user's Approve control: asks LeafLab to apply that one proposal once. |
| `POST /help/setup/changes/{id}/decline` | The user's Decline control: marks the proposal declined. |

After a send the page shows a working indicator and polls `/help/setup/turn`
until the turn ends, then renders the reply. Leaving and returning reloads the
same server-side conversation from the user's own `leaflab_user_id`, never
from a request parameter; another user (including an admin) cannot list, read
or send to it. Off, over the daily limit (with the UTC retry time),
unreachable and failed turns each render a plain notice; failures offer Retry.
The page warns that typed text is stored and never asks for secrets. Model
text is escaped, and only `http://`/`https://` URLs become links. A fenced
`help-summary` block renders as a copyable block with a one-click Copy summary
control (selection fallback when the async clipboard is unavailable). An
unconfigured or unreachable whagent-net leaves every other page working.

## Auth (FR1, FR3, NFR3)

Uses `libs/go/htmxauth`'s **DB-backed** session manager exclusively — like
`tools/app_registry/ui`, unlike `manmanv2/ui`, this UI never falls back to
cookie-only sessions. `PG_DATABASE_URL` is required at boot; if the
`ui_sessions` table is missing, the DB session manager's preflight
(`libs/go/htmxauth`) fails startup with a message naming the table and the
migration that owns it
(`leaflab/migrate/schema/migrations/014_ui_sessions.up.sql`).

`AUTH_MODE=none` runs without an OIDC provider, for local development —
see `leaflab/Tiltfile`, which sets `AUTH_MODE=none` and `GRPC_AUTH_MODE=none`
for `leaflab-ui`, matching `leaflab-api`'s own unauthenticated local-dev
default. Being authenticated is the only requirement most routes enforce;
the one exception is `/admin/boards` (see "Screens" above), which also
requires the admin role — enforced server-side by `leaflab-api`'s
`requireAdmin`, never re-derived locally by this UI.

## Verified email and the sharing rollout

Every web sign-in records the identity provider's `email_verified` claim on
`htmxauth.UserInfo.EmailVerified` and, through `upsertLeafLabUser`, on
`leaflab_user.email_verified` (migration 044). An absent or non-true claim
counts as unverified, and each later sign-in updates the stored value both
ways. Accounts that existed before the upgrade stay unverified until they
sign in again once.

**Production prerequisite for sharing:** the production sign-in service must
send a verified-email flag on the LeafLab web UI sign-in (confirmed for
production Keycloak by M15-01); without it every friend share or invitation
is refused. Accounts the identity provider never marks verified cannot be
shared with.

Locally, `leaflab/Tiltfile` seeds two verified users in `leaflab_user`:
`dev-user` (`dev@localhost`) and `dev-friend` (`friend@localhost`). Under
`AUTH_MODE=none` only, append `?dev_user=friend` to any UI URL to act as the
second user (it sets the `htmxauth_dev_user` cookie; `?dev_user=dev-user`
switches back). The selection is ignored under `AUTH_MODE=oidc`, and the
selected subject is forwarded to `leaflab-api` in the dev access token.

## Identity resolution (FR2)

On successful interactive sign-in, this UI upserts a `leaflab_user` row
keyed on the OIDC `sub` claim: created on first sign-in, reused on every
later sign-in. The upsert also stores the provider's `email_verified` claim
(see "Verified email and the sharing rollout"). No service caller, background
job, or gRPC handler mints a row — only interactive sign-in does, and signing
in claims nothing (no board, region, or plant ownership is created or
implied).

## gRPC (NFR2)

All board/sensor domain data comes from `leaflab-api` over gRPC, forwarding
the logged-in user's own access token via `libs/go/grpcauth`
(`grpc_client.go`). This UI's only direct database use is `htmxauth`
session storage, the `leaflab_user` upsert above, and setup help's own
conversation/usage tables via `leaflab/ui/setuphelp` — it never issues SQL
against `board`, `sensor`, `sensor_reading`, or any `v_*` view.

## Local development

```sh
cd leaflab && tilt up
```

The UI is forwarded to `http://localhost:8080`. See [ENV.md](ENV.md) for
every environment variable.
