# Smart-pot outer shell

A parametric, faceted pot shell that wraps a plain dark nursery-pot liner. It
keeps the liner out of runoff, gives the TCA9548A mux a side-mounted bay, carries
a small air/light sensor pod, and has a chopstick-sized hole on the opposite
side for an elevated light sensor.

![Smart-pot shell with mux bay and sensor pod on one face, chopstick hole on the other](smart-pot.png)

![Top-down view showing the bottom drain hole and four liner standoffs](smart-pot-inside.png)

## Dimensions

All values are millimetres and live at the top of `smart_pot.scad`.

| Feature | Default |
| --- | --- |
| Liner footprint | 90 bottom → 120 top, 100 tall (conical nursery pot) |
| Shell shape | 8-sided extruded polygon, 1.5 clearance per flat, 2.4 wall |
| Bottom drain + standoffs | Ø34 drain, four Ø9 × 6 standoffs on a Ø64 ring |
| Mux bay | 34 × 38 × 20 inside, for a 21.4 × 31.5 TCA9548A (HW-617) on 4 mm bosses |
| Sensor pod | 32 × 20 × 11 inside, below the mux bay; SHT31-D + BH1750 side by side |
| Chopstick hole | Ø8.2 through the opposite flat, 80 up, Ø14 reinforcement boss |
| Cable exits | Ø6 main bus + Ø4.2 channel holes in the bay; Ø5 sensor leads |

## Print and assemble

```sh
bazel build //leaflab/enclosures/smart_pot:smart_pot
```

Or open `smart_pot.scad` in OpenSCAD, render (F6), and export. Print upright on
the flat bottom with PETG or PLA, three walls, 0.2 mm layers. The bay, pod, and
chopstick boss all print without supports.

1. Drop the liner in and check that its rim sits above the shell and its base
   rests on the four standoffs.
2. Mount the TCA9548A on the bay bosses with four M3 screws; run the main bus
   through the Ø6 hole and the channel leads through the four Ø4.2 holes.
3. Set the SHT31-D and BH1750 breakouts on the pod ledges (the pod is open to
   the air for the temperature/humidity reading and daylight for the light
   reading); their leads exit the Ø5 holes in the pod floor.
4. Slide a chopstick through the Ø8.2 hole on the opposite side, tape or clip
   the elevated light sensor to the outer end, and bundle its wire back to the
   bay. The optional soil probe cable exits through the middle Ø6 bay floor hole.

The lid-less mux bay and sensor pod are open by design; if you need weather
cover, print a thin snap-on shroud from the same parameters. Check the fit of
your actual nursery pot and TCA9548A before committing a long print — the
defaults assume the common 90/120 mm tapered pot and the 2×12 HW-617 board.

## Rendering

```sh
OPENSCAD=openscad ./render.sh
```

Re-render and commit the PNGs whenever a dimension changes.
