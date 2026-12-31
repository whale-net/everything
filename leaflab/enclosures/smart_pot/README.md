# Smart-pot outer shell

A parametric pot shell with a round inner cavity and a fluted geometric outer
extrusion. It wraps a plain dark nursery-pot liner, keeps the liner out of
runoff, gives the TCA9548A mux a side-mounted bay, and carries dedicated raised
pods for the temperature/humidity and light sensors. A vertical chopstick
socket on the opposite rim holds the elevated light sensor above the plant.

![Smart-pot shell with fluted sides, mux bay, sensor pods, and vertical chopstick socket](smart-pot.png)

![Top-down view showing the round cavity, bottom drain hole, and four liner standoffs](smart-pot-inside.png)

![Underside showing the dished base, drain hole, and four optional foot sockets](smart-pot-bottom.png)

## Dimensions

All values are millimetres and live at the top of `smart_pot.scad`.

| Feature | Default |
| --- | --- |
| Liner footprint | 90 bottom → 120 top, 100 tall (conical nursery pot) |
| Shell | Round conical cavity, 1.5 radial clearance, 12-flute wavy outer extrusion, 3 mm lobe depth, 2.4 minimum wall |
| Bottom drain + liner standoffs | Ø34 drain, four Ø9 × 6 standoffs on a Ø64 ring |
| Dished underside | 4 mm raised center so the base never sits flat in runoff; prints upright without supports |
| Optional feet | Four Ø8 × 2.6 sockets in the dished base for the printable feet in `feet.scad` |
| Mux bay | 34 × 38 × 20 inside, for a 21.4 × 31.5 TCA9548A (HW-617) on 4 mm bosses |
| SHT31-D pod | 14 × 12 × 7 inside, on its own roofed nook 4 mm off the shell below the bay |
| BH1750 pod | 17 × 13 × 6 inside, on its own roofed nook 4 mm off the shell near the top rim |
| Soil probe | Optional Ø6 cable exit in the bay floor (center hole) |
| Chopstick socket | Vertical Ø8.2 blind bore, 4 mm above the rim, on the opposite side |

Both sensor pods are open at the front for air and light, have a roof overhang,
floor drain slots and a cable exit, and sit 4 mm proud of the shell so runoff
runs behind them instead of into the boards. The SHT31-D sits below the mux
bay; the light sensor sits high near the rim for a clearer view of incoming
light. The chopstick stands vertically in the rim socket, raising the second
light sensor above the foliage.

## Print and assemble

```sh
bazel build //leaflab/enclosures/smart_pot:smart_pot //leaflab/enclosures/smart_pot:feet
```

Or open `smart_pot.scad` in OpenSCAD, render (F6), and export. Print upright on
the dished base with PETG or PLA, three walls, 0.2 mm layers. The dished bottom,
bay, pods and socket print without supports. If you want a little more height
off wet surfaces, print the four pegs in `feet.scad` and glue them into the four
sockets on the underside.

1. (Optional) Glue the four printed feet into the underside sockets.
2. Drop the liner in and check that its rim sits above the shell and its base
   rests on the four interior standoffs.
3. Mount the TCA9548A on the bay bosses with four M3 screws; run the main bus
   through the Ø6 hole, the channel leads through the four Ø4.2 holes, and the
   optional soil probe lead through the middle Ø6 bay floor hole.
4. Rest the SHT31-D in the lower pod and the BH1750 in the upper pod; their
   leads exit the Ø4.5 holes in each pod floor.
5. Stand a chopstick in the vertical socket on the opposite rim, tape or clip
   the elevated light sensor near its top, and route the lead back to the bay.

The mux bay and sensor pods are open by design; if you need weather cover, print
a thin snap-on shroud from the same parameters. Check the fit of your actual
nursery pot and TCA9548A before committing a long print — the defaults assume
the common 90/120 mm tapered pot and the 2×12 HW-617 board.

## Rendering

```sh
OPENSCAD=openscad ./render.sh
```

Re-render and commit the PNGs whenever a dimension changes.
