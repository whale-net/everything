# Breakout boxes

Simple parametric enclosures for the LeafLab I2C hardware: a box for the
TCA9548A multiplexer and matching little boxes for the sensor breakouts. Every
box gets two mounting ears with a slot so it can be duct-taped down now and
hung with a 3M Command strip later.

![Mux box, two vented sensor boxes, and their lids in exploded view](breakout-family.png)

![Mux box with board bosses, main-bus exit, and four channel exits](mux-box.png)

![Small sensor box with the vented lid off](sensor-box.png)

## Parts

| File | Part | Inside (mm) | Notes |
| --- | --- | --- | --- |
| `mux_box.scad` | Mux enclosure body | 36 × 26 × 16 | Four 3 mm bosses for the TCA9548A M3 holes, cut flat beside the header rows to clear their solder joints; Ø6 main-bus exit, four Ø4.2 channel exits |
| `mux_lid.scad` | Mux friction-fit lid | — | Plain lid |
| `sensor_box.scad` | Sensor enclosure body | 22 × 16 × 14 | One Ø4.5 cable exit; fits SHT31-D or BH1750 |
| `sensor_lid.scad` | Sensor friction-fit lid | — | Four vent slots for air and light |
| `mux_dims.scad` | Shared mux dimensions | — | `mux_board_l`, `mux_board_w`, `mux_hole_inset`, derived mux cavity, `mux_box()` |
| `sensor_dims.scad` | Shared sensor dimensions | — | `sensor_ix`, `sensor_iy`, `sensor_ih`, `sensor_box()` |
| `box_lib.scad` | Shared library | — | `breakout_box()`, `breakout_lid()`, mounting tabs |
| `family.scad` | Preview layout | — | Renders the whole family for screenshots |

## Parameters

All dimensions in mm; the lid and body of a mated pair share the same values.
The mux and sensor cavities derive from their board/cavity sizes, keeping the
fixed 4.5 × 4.6 mm mux clearance and 0.3 mm lid plug clearance.

| Model(s) | Variable | Default | Range `[min:step:max]` | Meaning |
| --- | --- | --- | --- | --- |
| `mux_box`, `mux_lid` | `mux_board_l` | 31.5 | `24:0.1:40` | TCA9548A board length (long edge) |
| `mux_box`, `mux_lid` | `mux_board_w` | 21.4 | `20.5:0.1:30` | TCA9548A board width (short edge) |
| `mux_box` | `mux_hole_inset` | 4.5 | `3:0.5:6` | Board mounting hole inset from each corner |
| `sensor_box`, `sensor_lid` | `sensor_ix` | 22 | `18:1:30` | Sensor cavity length |
| `sensor_box`, `sensor_lid` | `sensor_iy` | 16 | `12:1:24` | Sensor cavity width |
| `sensor_box` | `sensor_ih` | 14 | `12:1:24` | Sensor cavity height |

The mounting ears are 8 mm long and 1.6 mm thick with a 4.2 × 5.5 mm slot,
flush with the box floor so the part prints flat without supports. That flat
ear is what a Command strip or duct tape sticks to.

## Print and assemble

```sh
bazel build //leaflab/enclosures/breakout_box:all
```

Or open the `.scad` files directly and export each STL. Print the boxes
bottom-down and the lids with the plug pointing up (the lid files are oriented
that way). Print in PLA or PETG, three walls, 0.2 mm layers, no supports.

1. Screw the TCA9548A onto the four bosses in the mux box (M3 self-tapping into
   the 2.8 mm pilots). Feed the main bus through the Ø6 end and the four
   channel cables through the Ø4.2 holes.
2. Seat each sensor breakout in its own box, run its lead out the Ø4.5 hole,
   and press the vented lid on. The SHT31 reads through the vents; the BH1750
   needs the vented lid aimed toward the light.
3. Stick the ears down with duct tape for now, or stick a Command strip across
   the flat pair of ears when you want it removable.

Tune the dimensions at the top of `box_lib.scad` (wall, tabs, clearance) or in
the per-box `.scad` files; the lid plug shrinks by `fit_clearance` per side.

## Rendering

```sh
OPENSCAD=openscad ./render.sh
```

Re-render and commit the PNGs whenever a dimension changes.
