# Sensor hub enclosure

One fused enclosure for the LeafLab I2C local sensors: a TCA9548A mux bay with
two sensor pods printed onto its side, so the three boards sit on one tidy
block with no loose breakout boxes.

The main bus enters the mux bay through the -X wall. Two open-topped slots
through the divider carry the channel leads straight into each pod, so every
jumper from the mux to a sensor stays inside the enclosure and the leads drop
in from above. The humidity pod gets a
louvered lid over the SHT31-D DFN; the light pod is left open at the surface so
the BH1750 sits uncovered in daylight.

Two -X wall variants share one body: the default Ø6 bus hole, and a terminal
tower that seats a 4-way 5.08 mm screw block (KF301-style) so the incoming
V / GND / SCL / SDA wires clamp from outside.

![Fused sensor hub with the mux and both sensors wired in place](sensor-hub.png)

![The two lids lifted off the hub body](sensor-hub-lids.png)

![Terminal-block variant with the 4-way bus block and internal jumpers](sensor-hub-terminal.png)

![Terminal-block variant with the two lids lifted](sensor-hub-terminal-lids.png)

## Parts

| File | Part | Inside (mm) | Notes |
| --- | --- | --- | --- |
| `hub_body.scad` | Fused body (Ø6 bus hole) | mux 36 × 26 × 16, pods 22 × 16 × 20 (light pod 26 deep) | Four mux bosses, Ø6 main-bus exit, two open-topped wire slots, open-topped light pod |
| `hub_body_terminal.scad` | Fused body (terminal block) | same | Adds the -X terminal tower: 4-way 5.08 mm block pocket, top-open for fitting and screwdriver access, with a pin chase into the bay |
| `hub_lid_mux.scad` | Mux friction-fit lid | — | Plain lid, same as the breakout-box mux lid |
| `hub_lid_humid.scad` | SHT31-D pod lid | — | Three louver slots starting over the DFN aperture |
| `hub_lib.scad` | Shared library | — | Layout constants, `hub_body()`, the humidity lid |
| `family.scad` | Preview layout | — | Body with boards, wire runs, and the lids (`-D show_lids=false` / `-D show_wires=false`) |
| `family_terminal.scad` | Terminal preview layout | — | Same with the terminal block mock and the clamp-then-jumper wire run |

## Parameters

All dimensions in mm. The mux bay dimensions come from
`../breakout_box/mux_dims.scad`, so the bay and its lid share the same board
size and fixed 4.5 × 4.6 mm cavity clearance. The SHT31-D and BH1750 pods are
fixed size.

| Model(s) | Variable | Default | Range `[min:step:max]` | Meaning |
| --- | --- | --- | --- | --- |
| `hub_body`, `hub_body_terminal`, `hub_lid_mux` | `mux_board_l` | 31.5 | `24:0.1:40` | TCA9548A board length (long edge) |
| `hub_body`, `hub_body_terminal`, `hub_lid_mux` | `mux_board_w` | 21.4 | `20.5:0.1:30` | TCA9548A board width (short edge) |
| `hub_body`, `hub_body_terminal` | `mux_hole_inset` | 4.5 | `3:0.5:6` | Board mounting hole inset from each corner |

`hub_lid_humid` has no adjustable size.

## Wiring layout

1. **In:** the main bus (VIN GND SCL SDA) passes through the Ø6 hole in the
   mux bay's -X wall, level with the mux's main-bus pin row so the leads run
   straight onto the header — or, on the terminal variant, clamps into the
   4-way block in the -X tower and jumpers from its pins through the floor
   chase to the same pin row.
2. **Mux:** the TCA9548A screws down onto the four 3 mm bosses (M3 self-tapping
   into the 2.8 mm pilots). Both 12-pin rows stay clear of the walls and of
   the bosses, which are cut flat beside them.
3. **Internal:** one 6 mm open-topped slot through the divider feeds each pod,
   cut full height to the top of the pods so the leads lay in from above. The
   humidity slot lines up with the SHT31-D header row, the light slot with the
   BH1750 header row, so each 4-wire lead runs straight from the mux channel
   pins to the sensor without leaving the box.

Each sensor board sits with its header row facing the slot and its sensing
element toward the +X end of its pod: the SHT31 DFN under the louver, the
BH1750 optical window at the open top of the light pod. Trim the header tails
flush (or fit the board on a 1.5 mm pad) so the pins do not bottom out on the
floor. The pods are 20 mm tall and the light pod 26 mm deep, which leaves room
to clamp the channel leads into a 4-pin screw terminal and bend the cable
under the lid.

## Print and assemble

```sh
bazel build //leaflab/enclosures/sensor_hub:all
```

Or open the `.scad` files directly and export each STL. Print the body
bottom-down and the lids plug-up (the lid files are oriented that way). Print in
PLA or PETG, three walls, 0.2 mm layers, no supports: the wire slots are open at
the top, so there is nothing to bridge.

1. Screw the mux into the bay, feed the main bus through the Ø6 hole, and lay
   the two channel leads into the slots on their way to the pods.
2. Seat the SHT31-D in the -Y pod and the BH1750 in the +Y pod, plug each lead
   onto its header row, and press the louvered lid onto the humidity pod. The
   light pod stays open — do not cover it.
3. Press the plain lid onto the mux bay. The two ears on the ends take duct
   tape or a Command strip, same as the breakout boxes.

## Terminal-block variant

`hub_body_terminal.scad` swaps the Ø6 hole for a tower on the -X wall holding a
4-way 5.08 mm screw block (KF301-style, 20.6 × 10.0 × 10.2 mm):

- The block drops in from the open top and sits on two side ledges at a
  4 mm-pin-height seat; the top stays open with the mux lid on, so the screws
  are reachable without opening the enclosure.
- Four Ø3.4 wire entries in the tower's outer wall line up with the block's
  wire entries (5.08 mm pitch) for the stripped bus wires.
- A chase under the seat catches the block's solder pins and opens through the
  wall into the mux bay, so the four jumpers to the mux pin row never leave the
  box.
- The -X mounting ear moves to the tower's outer face; the +X ear is unchanged.

Tune the block sizes at the top of `hub_lib.scad` (`tb_len`, `tb_depth`,
`tb_height`, `tb_pitch`, `tb_chase_h`) if your blocks differ; everything in the
tower derives from them.

Tune the dimensions at the top of `hub_lib.scad`; the humidity louver and plug
depth derive from the board placement constants, so moving the SHT31 moves its
louver with it.

## Rendering

```sh
OPENSCAD=openscad ./render.sh
```

Re-render and commit the PNG whenever a dimension changes.
