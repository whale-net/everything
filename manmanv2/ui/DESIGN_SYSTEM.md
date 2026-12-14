# ManMan V2 Design System

How operator pages in `manmanv2/ui` are built: daisyUI 5 on
`libs/go/htmxui`, htmx 4, and the shared components in
`manmanv2/ui/components`. Layout and copy come from the wireframes in
`manmanv2/ui/design/wireframes-spa/`; this doc covers the building blocks.

The general rules for every htmx app in the repo (layout archetypes, quality
floor, confirmations) live in the `design-htmx-ui` skill. This doc adds the
manmanv2 specifics.

---

## Principles

- **daisyUI semantic classes only.** `btn-primary`, `badge-warning`,
  `bg-base-100`, `text-base-content/70`, `border-base-300`. No raw Tailwind
  palette utilities (`bg-<hue>-<shade>`, `text-<hue>-<shade>`, dark-variant
  pairs), no arbitrary-value sizes, no hand-written CSS in the app. If a
  colour is wrong in a theme, fix it in `libs/go/htmxui/themes.css`.
- **One primary object and one primary action per page.** Statuses render
  as badges. Users never type IDs; pick from a list.
- **Mutations swap in place.** No full-page reloads after a POST; the
  response re-renders the affected fragment and reports through a toast.
- **Reuse before you build.** If a component below covers the case, use it.
  Add a new shared component only when two pages need it.
- **Sentence case everywhere.** No uppercase eyebrow labels (`uppercase` is
  banned by the lint).

---

## Colour and Themes

Themes are `light`, `night` and `oled` (plus the `sunset` proof of concept),
defined once in `libs/go/htmxui/themes.css` and switched by
`htmxui.ThemeSwitcher`, which sets `data-theme` on `<html>`. Switching is
instant; there is no reload.

| Role | Class family | Meaning |
|------|--------------|---------|
| `primary` (indigo) | `btn-primary`, `badge-primary`, `bg-primary` | The page's main action; deployed/scheduled |
| `success` (green) | `badge-success`, `bg-success` | Running, healthy, succeeded |
| `warning` (yellow) | `badge-warning`, `bg-warning` | Needs attention, safe to ignore for now; transitional states |
| `error` (red) | `btn-error`, `badge-error`, `bg-error` | Cannot be ignored, or unsafe to click casually |
| `accent` (cyan) | `badge-accent` | A deployment override: where a value lives, not a problem |
| `neutral` / `base-*` | `bg-base-100/200/300`, `text-base-content` | Surfaces, borders, body text |

- Surfaces: `bg-base-200` page, `bg-base-100` cards, `border-base-300`
  borders.
- Secondary text: `text-base-content/70`; empty values: `text-base-content/60`.
- `bg-neutral` is the near-black sidebar colour on the dark themes. Do not
  use it for dots or badges that must be seen on a card.
- Night and oled use OKLCH with semantic colours around 70-85% lightness,
  so solid fills take dark text. Type is one sans and one mono family on a
  compressed scale with a 13px floor (`text-xs`).

Theme-specific fixes go in `themes.css` as variable overrides (see the
`.badge-soft.badge-neutral` and `.badge-soft.badge-warning` rules there).
Keep every per-theme block defining the same variable keys; the parity
test in `libs/go/htmxui/htmxui_test.go` enforces it.

---

## Buttons

Plain daisyUI classes, or `htmxui.Button` when you want the variant typed.

| Action | Classes |
|--------|---------|
| The page's primary action (Create, Save, Deploy, Start) | `btn btn-primary` |
| Destructive or disruptive (Delete, Stop) | `btn btn-error` |
| Secondary actions (Restart, Cancel, Back, Discard) | `btn btn-ghost` or `btn` |
| Compact in-row actions | add `btn-sm` |

```templ
<button type="submit" class="btn btn-primary">Save</button>
@htmxui.Button(htmxui.ButtonError, htmxui.ButtonSizeSM, false, templ.Attributes{"type": "submit"}) {
	Stop
}
```

- At most one `btn-primary` in view per scope.
- Destructive actions confirm first: `hx-confirm` for single actions (as
  `DeploymentHeader` does), `htmxui.Confirm` for a danger zone at the bottom
  of the page.
- `btn-xs` is banned; `btn-sm` is the smallest size. `themes.css` already
  sets the touch-target height for `.btn`.

---

## Badges and Status

Use the shared status helpers for every status a page shows (game, config,
deployment, session, backup, host). Never print a raw enum.

| Component | Use for |
|-----------|---------|
| `StatusBadge(status)` | A status as a sentence-case `badge-sm badge-soft` badge |
| `StatusBadgeClass(status)` | The badge classes when you need your own element |
| `StatusLabel(status)` | Just the label: `never_deployed` becomes "Never deployed" |
| `StatusDot(status)` / `StatusDotClass` | A small dot for tree rows and the top bar |
| `SourceBadge(src)` | Where a setting comes from: Game default, Config, Deployment override |
| `RestartBadge(state)` | Pending-restart label, variant and tooltip |

Tone mapping (`statusTone` in `components/status_badge.templ`):

| Tone | Statuses |
|------|----------|
| success | running, active, online, succeeded, completed, ready, healthy, installed |
| warning | pending, starting, stopping, queued, in progress, installing, draining, restarting |
| error | crashed, failed, error, lost, unhealthy, expired, validation error, no host available |
| primary | deployed, scheduled, started |
| neutral | anything else |

Dots for stopped, never-deployed, offline and inactive rows are dimmed
(`bg-base-content opacity-40`). Unmapped statuses get a muted
`bg-base-content/70` dot so they stay visible on every theme.

```templ
@components.StatusBadge(session.GetStatus())
<span class="flex items-center gap-2">
	@components.StatusDot(dep.Status)
	{ dep.Name }
</span>
```

For other badges use `badge badge-sm` with a semantic colour, soft
(`badge-soft`) for status-like tags. Counts that demand attention use solid
`badge-error` (see `SectionBadge`).

---

## Time

| Component | Use for |
|-----------|---------|
| `TimeAgo(t)` | Relative time ("14m ago", "1h 14m ago") with the absolute time on hover; zero renders "Never" |
| `TimeAgoUnix(sec)` | `TimeAgo` for a proto unix-seconds field |
| `RelativeTime(t, now)` / `AbsoluteTime(t)` | The same strings for your own markup |
| `RelativeTimeShort(t, now)` | Coarser form for dense rows: "12m ago", "3h ago", "3d ago" |
| `DayTime(t, now)` | Session start times: "Today 14:02", "Yesterday 19:40", "Dec 3 08:12" |
| `HumanDuration(d)` | Uptimes and run lengths: "3h 12m" |

```templ
<td>@components.TimeAgoUnix(session.GetStartedAt())</td>
```

Never format times with Go's default layouts or `time.Duration.String()`.

---

## Fields

Every form field is one of the shared field components, driven by
`components.Field` (label, name, typed value, hint, error, placeholder,
required/disabled, mono, number bounds). Each renders a daisyUI 5
`fieldset` with a `fieldset-legend`, a full-width control, and a hint or
error line beneath.

| Component | Control |
|-----------|---------|
| `TextField(f)` | Single-line input (`InputType` for password, url, ...) |
| `NumberField(f)` | Numeric input bounded by `Min`/`Max`/`Step` |
| `SelectField(f, options)` | Select from `[]SelectOption` |
| `TextareaField(f, rows)` | Multi-line text |
| `ToggleField(f, checked)` | On/off toggle |
| `RadioCards(f, options)` | A few mutually exclusive choices with descriptions |

```templ
@components.TextField(components.Field{
	Label: "Name",
	Name:  "name",
	Value: form.Name,
	Hint:  "Shown in the Games tree.",
	Error: errs["name"],
})
```

`Value` is the typed value, re-rendered as-is, so a rejected draft keeps
what the operator entered. `Error` replaces `Hint` and marks the control
invalid. Do not hand-roll `form-control`/`label-text` markup; those classes
are banned.

---

## Editors and Save Safety

Every editor follows the save-safety model in
`design/wireframes-spa/SAVE_SAFETY.md`: drafts post as a whole, saves carry
the version they were loaded from, and a stale save becomes a conflict
rather than an overwrite.

| Component | Role |
|-----------|------|
| `EditorFrame(EditorFrameData)` | Wraps one scope's form: hidden version, unsaved bar, validation, failed-save and conflict alerts |
| `EditorLayout(EditorLayoutData)` | Master/detail: ordered item list on the left, the selected item's form on the right |
| `OrderedList(OrderedListData, items)` | Rows with add, reorder (buttons and Alt+Arrow) and remove; lists may nest |
| `UnsavedBar`, `ValidationErrors`, `SaveFailedAlert`, `ConflictAlert` | Rendered by `EditorFrame` from its `State` |
| `EditorLeaveGuard(scope)` | Prompts before leaving with a dirty draft |

`EditorFrameData.State` is one of `EditorClean`, `EditorDirty`,
`EditorInvalid`, `EditorSaveFailed`, `EditorConflict`.

```templ
@components.EditorFrame(frame) {
	@components.EditorLayout(components.EditorLayoutData{
		ID:       "volumes",
		Title:    "Volumes",
		Items:    items, // []EditorItem, each with its Detail form
		Selected: selected,
		List:     components.OrderedListData{Name: "volume", AddLabel: "Add volume", Reorder: true, Remove: true, ItemNoun: "volume"},
	})
}
```

- List ops post the whole draft as `op=<list>:<kind>[:<index>]`; handlers
  decode them with `ParseListOp` and apply them with `ApplyListOp`.
- Every item's fields stay in the form, so switching items never loses the
  draft. Mark items `Invalid` or `Muted` rather than dropping them.
- Server handlers live in `editor_save.go`; follow an existing editor
  (`handlers_config_volumes_editor.go`) rather than inventing a new flow.

---

## Tree Rows

`TreeView(label)` wraps a nested tree and keeps exactly one row selected;
`TreeRow(TreeRowData)` renders one row with slots for `Label`, `Detail` and
`Action`, a status dot from `Status`, and its children one guide line
deeper. `Label` and `Detail` sit inside the row's select link; put anything
clickable besides the action (a copy button) in `Aside`, which renders
outside it. Label, Detail and Aside share one wrapping line with the action
at the end. `Dashed` marks rows with nothing deployed yet, `Attention` gives
a red border, and `Ancestor` shades rows above the selection (kept current
on click). For a connect address in a row use `ConnectAddressInline`: the
address itself copies. Used by the Games tree (game > config > deployment) and Workshop
(library > addon).

```templ
@components.TreeView("Games") {
	@components.TreeRow(components.TreeRowData{
		ID: "game-7", Href: components.GamePageURL(7),
		Expandable: true, Label: gameLabel(g),
	}) {
		@components.TreeRow(components.TreeRowData{ID: "cfg-12", Depth: 1, Status: "running", Label: cfgLabel(c)})
	}
}
```

Selection uses `border-primary bg-primary/10` with `aria-current`; do not
add your own highlight classes.

---

## Deployment Header and Rail

Every deployment-scoped page opens with the same header and right rail.

- `DeploymentHeader(DeploymentHeaderData)` — `LevelPath` breadcrumb, name,
  `StatusBadge`, connect address while running, optional password reveal,
  and the primary actions for the current status
  (`DeploymentHeaderActions`: Deploy, Start, or Restart + Stop). Actions
  post with `from=deployment-header` (`DeploymentHeaderFrom`), and the
  handler re-renders the header in place (`DeploymentHeaderID`) plus a
  toast.
- `DeploymentRail(DeploymentRailData)` — live status, server and config,
  live session uptime, last backup, and quick links filtered by role
  (`DeploymentQuickLinks`, `VisibleQuickLinks`; admin-only links hide for
  everyone else).
- `LevelPath(items)` / `LevelDot(level)` — the Games > game > config >
  deployment path and per-level dots, usable outside the header.

```templ
<div class="grid gap-6 lg:grid-cols-[1fr_18rem]">
	<div>
		@components.DeploymentHeader(header)
		<!-- tab content -->
	</div>
	@components.DeploymentRail(rail)
</div>
```

---

## Workspace Shell and Top Bar

`WorkspaceLayout(WorkspaceData)` is the one page shell: a left sidebar
(Games, Activity, Servers, Backups, Workshop) and a top bar with jump
search, fleet counts, theme switcher and user menu. Every page renders in
it; set `Active` to the page's `WorkspaceSection`.

```templ
@components.WorkspaceLayout(components.WorkspaceData{Layout: layout, Active: components.SectionGames}) {
	<!-- page body -->
}
```

- `JumpSearch` / `JumpResults` — the "/" jump box; results come from
  `ShellSearchPath`.
- `ShellCounts` — running and crashed deployment counts, each linking to
  the filtered Games tree.
- `SectionBadge` — a sidebar item's attention count. `ShellStatusFragment`
  refreshes the counts and swaps every badge out of band.
- When `Status` is nil the counts load lazily from `ShellStatusPath`.

The legacy `components.Layout` shell and `HeroHeader` are retired; see the
lint section.

---

## Errors, Toasts and Pending State

htmx 4 swaps 4xx/5xx bodies by default. The UI never wants that, so:

- `ToastRegion()` (rendered by `WorkspaceLayout`) is the single place
  success and error toasts land. Its `htmxErrorRouting` script cancels the
  swap of any error response and shows the response text as an error toast;
  a network failure shows "Couldn't reach the server".
- Handlers report through the helpers in `htmx_feedback.go`:
  - `writeActionResult(w, r, err, action, success)` — actions with nothing
    to swap: success toast + 204, or the reason (naming the missing
    permission on PermissionDenied).
  - `writeHTMXError(w, r, code, message)` — failures: error toast and
    `HX-Reswap: none`.
  - `renderFormWithErrors(w, r, form, message)` — validation failures
    re-render the form with **200** so the typed input and inline errors
    stay on screen.
  - `setToast(w, type, message)` — adds a toast to a response that also
    swaps a fragment (via the `HX-Trigger` `showToast` event).
- Messages are plain language: "Could not restart this deployment: host is
  offline", never a raw gRPC error.
- Opting out: a response that sets `HX-Reswap`, or an element with
  `hx-status:*`, handles its own errors.
- **Pending state:** `PendingIndicator(id)` is a spinner shown while a
  request is in flight; point the trigger's `hx-indicator` at `#<id>`.

```templ
<button class="btn btn-primary" hx-post={ url } hx-indicator="#save-pending">Save</button>
@components.PendingIndicator("save-pending")
```

---

## Banned Classes and the Legacy Lint

`manmanv2/ui/pages/legacy_lint_test.go` (`bazel test
//manmanv2/ui/pages:legacy_lint_test`) scans every `.templ` in `pages/` and
`components/`:

- **Check A — banned classes:** `form-control`, `label-text`,
  `label-text-alt`, `input-bordered`, `select-bordered`, `btn-xs`,
  `input-xs`, `uppercase` (daisyUI-4-era markup and eyebrow labels).
- **Check B — legacy shell:** any reference to `components.Layout` or
  `components.HeroHeader` (use `WorkspaceLayout` and a plain page header).

Both allowlists (`allowlistA`, `allowlistB`) are **shrink-only**:

- Never add an entry. New or touched code must pass without one.
- When you migrate a file, delete its entry. The test fails if an
  allowlisted file is clean or no longer exists.
- Entries are grouped by owning task with two blank lines between groups,
  so parallel removals do not conflict. Keep that spacing.
- Both lists must be empty when M11 closes.

Raw colour utilities are not linted yet; reviewers reject them.

---

## Screenshot Evidence

Every PR that changes a page attaches screenshots of the built page beside
its wireframe, in light and night, at 1440x900.

```
bazel run //manmanv2/ui/screenshot -- --list                 # registered page keys
bazel run //manmanv2/ui/screenshot -- <page-key>             # writes to $TMPDIR/manmanv2-screenshots
bazel run //manmanv2/ui/screenshot -- <page-key> --out /tmp/shots
```

This renders the page from fixture view-models (no gRPC, DB or auth) and
writes `<key>-{build,wireframe}-{light,night}.png`. Attach all four,
pairing each build shot with its wireframe shot. Chrome comes from
`CHROME_BIN`, else `google-chrome`/`chromium` on `PATH`; Tailwind and
daisyUI load from the CDN, so network access is needed.

To register a page, add `manmanv2/ui/screenshot/fixtures_<page>.go` whose
`init()` calls `Register(Fixture{Key, Wireframe, Title, Page})`.
`fixtures_games.go` is the worked example.

---

## JavaScript Integration

Templ expressions inside `<script>` tags are emitted as literal text. Pass
dynamic values through data attributes and read them in the script:

```templ
<div id="my-script" data-session-id={ fmt.Sprintf("%d", data.Session.SessionId) }></div>
<script>
  const sessionId = parseInt(document.getElementById('my-script').dataset.sessionId);
</script>
```

Prefer templ `script` components or Alpine (`x-data`) for small behaviour,
as the shared components do.

---

## Legacy Components

Still present while pages migrate; do not add new uses.

- `components.Layout` and `components.HeroHeader` — replaced by
  `WorkspaceLayout` and a plain page header (lint Check B).
- `FormInput`, `FormSelect`, `FormTextarea` (`components/ui.templ`) —
  replaced by the field components.
- `components.Alert` — use `htmxui.Alert` for inline banners and toasts for
  request results.

Still current from `components/ui.templ`: `EmptyState`, `DLItem*`,
`Table`/`TableInline`. Shared primitives (`htmxui.Button`, `Badge`,
`Card`, `Confirm`, `Alert`) come from `libs/go/htmxui`; do not rebuild
them locally.

---

## Resources

- Components: `manmanv2/ui/components/`
- Wireframes: `manmanv2/ui/design/wireframes-spa/` (and its
  `SAVE_SAFETY.md`)
- Shared primitives and themes: `libs/go/htmxui/README.md`,
  `libs/go/htmxui/themes.css`
- Screenshot tool: `manmanv2/ui/screenshot/`, and "Page Screenshots" in
  `manmanv2/ui/README.md`
- Repo-wide htmx UI rules: the `design-htmx-ui` skill
