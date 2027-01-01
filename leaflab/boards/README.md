# boards — board knowledge data package

LeafLab's board knowledge is looked-up data keyed by board type, never Go code
or prompt text. Each board type is one YAML file under `data/`, parsed by
`Load` and served by `ListBoardTypes`, `GetBoardDescription`, and
`TroubleshootBoard` (or the `Catalog` methods of the same names).

## Adding a board type

Drop a new `data/<type>.yaml` file with a `type` field matching the board type
key and the sections below. The embedded loader globs `data/*.yaml`, so the
type is listed and served with no Go change.

## Description schema

- `type`, `name`
- `identifying_features`: visible features that identify the board
- `pins`: `{name, gpio, function}`
- `button_led`, `modes`, `flashing`, `provisioning`: lists of
  `{title, summary, steps: [{do, check}]}`
- `troubleshooting`: lists of `{symptom, aliases: [], cause, next_step}`
- `wiring`: per-part wiring tables (empty where LeafLab has no wiring)

`Description.WiringEntries` returns the board's wiring tables, or
`NoWiringAnswer` ("LeafLab has no wiring for this.") when there are none,
never invented pins. `MuxPlanningAnswer` is the current answer to a
multiplexer layout request: not yet offered, none proposed.

An unknown board type returns a typed error (`ErrUnsupportedBoardType`, or
`UnsupportedBoardTypeError` with the requested type) and no other board's
facts.
