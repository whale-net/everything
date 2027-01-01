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
- `wiring`: per-part wiring tables, each `{part, aliases: [], unplug_first, supply_voltage, pins: [{sensor_pin, board_pin, note}], i2c_address, address_select, pull_ups, chip_specific_pins: [{sensor_pin, board_pin, note}]}` (empty where LeafLab has no wiring)

`Wiring(boardType, part)` (and `Catalog.Wiring`) returns the wiring table for a
part, matching `part` and its `aliases` case-insensitively and ignoring spaces
and punctuation, so `SHT31-D` finds the SHT3x entry. A part with no entry
returns `NoWiringError` (`ErrNoWiring`) and no pin assignments.

`Validate(description)` checks the required sections and that wiring exists for
every configurable chip type from the firmware chip enum (`RequiredWiringParts`,
which is derived from the enum, not a fixed list) plus the TCA9548A. A missing
part returns `IncompleteDescriptionError` naming the board type and the part.
`Load` does not validate, so data-only test descriptions stay minimal; tests
run `Validate` over the embedded descriptions.

`Description.WiringEntries` returns the board's wiring tables, or
`NoWiringAnswer` ("LeafLab has no wiring for this.") when there are none,
never invented pins. `MuxPlanningAnswer` points a multiplexer layout request
at `plan_mux_wiring`, keeping the refusal (cannot yet plan one, none proposed)
when that tool is not available.

An unknown board type returns a typed error (`ErrUnsupportedBoardType`, or
`UnsupportedBoardTypeError` with the requested type) and no other board's
facts.
