# Sensor hub enclosure

One fused enclosure for the LeafLab I2C local sensors: a TCA9548A mux bay with
two sensor pods printed onto its side, so the three boards sit on one tidy
block with no loose breakout boxes.

The main bus enters the mux bay through the -X wall. Two wire tunnels through
the divider carry the channel leads straight into each pod, so every jumper
from the mux to a sensor stays inside the enclosure. The humidity pod gets a
louvered lid over the SHT31-D DFN; the light pod is left open at the surface so
the BH1750 sits uncovered in daylight.

![Fused sensor hub with the mux and both sensors wired in place](sensor-hub.png)

![The two lids lifted off the hub body](sensor-hub-lids.png)

## Parts

| File | Part | Inside (mm) | Notes |
| --- | --- | --- | --- |
| `hub_body.scad` | Fused body | mux 36 × 26 × 16, pods 22 × 16 × 12 | Four mux bosses, Ø6 main-bus exit, two internal wire tunnels, open-topped light pod |
| `hub_lid_mux.scad` | Mux friction-fit lid | — | Plain lid, same as the breakout-box mux lid |
| `hub_lid_humid.scad` | SHT31-D pod lid | — | Three louver slots starting over the DFN aperture |
| `hub_lib.scad` | Shared library | — | Layout constants, `hub_body()`, the humidity lid |
| `family.scad` | Preview layout | — | Body with boards, wire runs, and the lids (`-D show_lids=false` / `-D show_wires=false`) |

## Wiring layout

1. **In:** the main bus (VIN GND SCL SDA) passes through the Ø6 hole in the
   mux bay's -X wall, level with the mux's main-bus pin row so the leads run
   straight onto the header.
2. **Mux:** the TCA9548A screws down onto the four 3 mm bosses (M3 self-tapping
   into the 2.8 mm pilots). Both 12-pin rows stay clear of the walls.
3. **Internal:** one 6 × 6 mm tunnel through the divider feeds each pod. The
   humidity pod tunnel lines up with the SHT31-D header row, the light pod
   tunnel with the BH1750 header row, so each 4-wire lead runs straight from
   the mux channel pins to the sensor without leaving the box.

Each sensor board sits with its header row facing the tunnel and its sensing
element toward the +X end of its pod: the SHT31 DFN under the louver, the
BH1750 optical window at the open top of the light pod. Trim the header tails
flush (or fit the board on a 1.5 mm pad) so the pins do not bottom out on the
floor.

## Print and assemble

```sh
bazel build //leaflab/enclosures/sensor_hub:all
```

Or open the `.scad` files directly and export each STL. Print the body
bottom-down and the lids plug-up (the lid files are oriented that way). Three
walls, 0.2 mm layers, no supports: the wire tunnels are 6 mm bridges.

1. Screw the mux into the bay, feed the main bus through the Ø6 hole, and
   thread the two channel leads through the tunnels into their pods.
2. Seat the SHT31-D in the -Y pod and the BH1750 in the +Y pod, plug each lead
   onto its header row, and press the louvered lid onto the humidity pod. The
   light pod stays open — do not cover it.
3. Press the plain lid onto the mux bay. The two ears on the ends take duct
   tape or a Command strip, same as the breakout boxes.

Tune the dimensions at the top of `hub_lib.scad`; the humidity louver and plug
depth derive from the board placement constants, so moving the SHT31 moves its
louver with it.

## Rendering

```sh
OPENSCAD=openscad ./render.sh
```

Re-render and commit the PNG whenever a dimension changes.
