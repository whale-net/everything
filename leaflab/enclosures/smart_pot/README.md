# Smart-pot outer shell

A parametric pot shell with a round inner cavity and a fluted geometric outer
extrusion. It wraps a plain dark nursery-pot liner, keeps the liner out of
runoff, and gives the TCA9548A mux a side-mounted bay. Two shared dovetail
mounts at the rim take the print-in-place sensor clip and, later, a chopstick
light-sensor holder.

![Smart-pot shell with mux bay and rim mounts](smart-pot.png)

![Top-down view showing the round cavity, bottom drain hole, and four liner standoffs](smart-pot-inside.png)

![Underside showing the dished base, drain hole, and four optional foot sockets](smart-pot-bottom.png)

![Clip-on sensor housing with dedicated SHT31-D and BH1750 nooks](sensor-clip.png)

![Sensor clip clipped onto the mux-side rail above the mux bay](smart-pot-clip.png)

## Parts

| File | Part |
| --- | --- |
| `smart_pot.scad` | Pot shell, mux bay, two rim mount rails |
| `sensor_clip.scad` | Clip-on housing for the SHT31-D, BH1750, and soil/sensor cable exits |
| `mount.scad` | Shared pot profile and dovetail mount, included by the pot and the clip |
| `feet.scad` | Optional glue-in feet for the underside sockets |
| `preview.scad` | Assembled render-only preview |

## Shared rim mount

`mount.scad` defines the dovetail rail (`mount_rail`) and the matching slide-on
channel (`mount_socket_cut`). The pot places rails at `mount_angles`
(`[0, 180]` by default; drop one entry for a single mount). The sensor clip
slides down onto either rail and stops on the rail's shelf; a future chopstick
holder can use the same rail without changing the pot.

The clip's back is cut with `pot_outer_solid(0.3)`, so it matches the fluted
shell profile with 0.3 mm print clearance.

## Clip sensor layout

The clip holds both local sensors in dedicated open-front nooks with their own
drain slots and floor cable exits:

| Nook | Board | Inside (mm) |
| --- | --- | --- |
| Left | SHT31-D (12 × 10) | 14 × 12 × 11 |
| Right | BH1750 (13.9 × 10.5) | 17 × 13 × 10 |
| Centre floor hole | Soil probe cable | Ø6 |

Both sensor leads exit through Ø4.5 holes in the nook floors. The cable exits
drop straight into the open front of the mux bay below.

## Dimensions

All values are millimetres and live at the top of the relevant file.

| Feature | Default |
| --- | --- |
| Liner footprint | 90 bottom → 120 top, 100 tall (conical nursery pot); customizable 75–95 bottom, 105–145 top, 80–130 tall |
| Shell | Round conical cavity, 1.5 radial clearance, 12-flute wavy outer extrusion, 3 mm lobe depth, 2.4 minimum wall |
| Bottom drain + liner standoffs | Ø34 drain, four Ø9 × 6 standoffs on a Ø64 ring |
| Dished underside | 4 mm raised center so the base never sits flat in runoff; prints upright without supports |
| Optional feet | Four Ø8 × 2.6 sockets in the dished base for the printable feet |
| Mux bay | 34 × 38 × 20 inside, for a 21.4 × 31.5 TCA9548A (HW-617) on 4 mm bosses; roof ramped 45° toward the outer face |
| Mount rails | Dovetail 20 × 4 mm, 14 tall, at angles 0° and 180°, bottom fixed 18 mm below the rim (82–96 above the base at the default height) |
| Sensor clip | 54 wide × 22 tall × 30 deep, clips over either rail |

## Customizing the liner size

Three parameters in `mount.scad` size the liner space, offered on both the pot
and the clip (both read the same values, so the clip stays fitted):

| Variable | Default | Range | Meaning |
| --- | --- | --- | --- |
| `liner_base_d` | 90 | 75–95 | Outside diameter at the liner base |
| `liner_top_d` | 120 | 105–145 | Outside diameter at the liner rim |
| `liner_h` | 100 | 80–130 | Outside height of the liner |

Measure the liner's outside bottom and top diameter and its outside height,
then render both parts with the same values, e.g.
`openscad -D liner_base_d=80 -D liner_top_d=110 -D liner_h=90 smart_pot.scad`.
The rail height and mux bay follow the rim automatically.

## Print and assemble

```sh
bazel build //leaflab/enclosures/smart_pot:all
```

Or open the `.scad` files directly in OpenSCAD, render (F6), and export. Print
the pot and clip upright with PLA or PETG, three walls, 0.2 mm layers. Nothing
needs supports. Rim-down (top of the pot on the bed) also works: the bay roof
and the bay's opening lip are ramped at 45°, so the bay carries itself; the
liner cavity's floor is the one overhang that still wants support. If you want
extra height off wet surfaces, print the four pegs in `feet.scad` and glue them
into the underside sockets.

1. (Optional) Glue the four printed feet into the underside sockets.
2. Drop the liner in and check that its rim sits above the shell and its base
   rests on the four interior standoffs.
3. Mount the TCA9548A on the bay bosses with four M3 screws; run the main bus
   through the Ø6 hole, the channel leads through the four Ø4.2 holes, and the
   optional soil probe lead through the middle Ø6 bay floor hole.
4. Seat the SHT31-D and BH1750 in their clip nooks, thread their leads and the
   soil probe cable through the floor exits.
5. Slide the clip down onto the mux-side rail until it seats on the stop shelf,
   then plug the sensor leads into the mux channel headers. Use the opposite
   rail later for the chopstick light-sensor holder.

Check the fit of your actual nursery pot and TCA9548A before committing a long
print — the defaults assume the common 90/120 mm tapered pot and the 2×12 HW-617
board.

See [HOWTO.md](HOWTO.md) for the print, assembly, wiring, and troubleshooting walkthrough.

## Rendering

```sh
OPENSCAD=openscad ./render.sh
```

Re-render and commit the PNGs whenever a dimension changes.
