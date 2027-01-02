# Smart-pot outer shell

A parametric pot shell with a round inner cavity and a fluted geometric outer
extrusion. It wraps a plain dark nursery-pot liner, keeps the liner out of
runoff, and carries a TCA9548A mux bay. Every protrusion has a 45° underside
chamfer, so the pot prints upright (base first) without supports. Dovetail
expansion rails at the rim take add-on modules: the sensor box slides onto a
rail, and a future chopstick light-sensor holder can use the other.

![Smart-pot shell with mux bay, fused bottom sensor box and rim mounts](smart-pot.png)

![Top-down view showing the round cavity, bottom drain hole, and four liner standoffs](smart-pot-inside.png)

![Underside showing the dished base, drain hole, and four optional foot sockets](smart-pot-bottom.png)

![Assembly preview: mux in its bay, SHT31-D and BH1750 in the fused sensor box, soil probe and leads to the distant controller board](smart-pot-preview.png)

![Close-up of the fused bottom sensor box with the vented friction-fit lid lifted off](smart-pot-sensor-box.png)

![Close-up of the mux bay side ports: one power-in slot between cable slots on both walls](smart-pot-mux-bay.png)

## Parts

| File | Part |
| --- | --- |
| `smart_pot.scad` | Pot shell: optional rim expansion rails, drain, feet sockets |
| `pot_sensor_box.scad` | Add-on module: sensor box (top board slots) over a merged TCA9548A mux holder with side ports |
| `pot_sensor_lid.scad` | Vented friction-fit lid for the add-on sensor box |
| `cable_blank.scad` | Friction-fit blank for one unused mux-bay cable slot |
| `power_blank.scad` | Friction-fit blank for the mux-bay power-in slot |
| `mount.scad` | Shared pot profile, dovetail rail and chamfered stop shelf |
| `sbox.scad` | Shared fused-sensor-box and lid dimensions |
| `ports.scad` | Shared mux-bay port slot sizes and blank geometry |
| `feet.scad` | Optional glue-in feet for the underside sockets |
| `preview.scad` | Assembled render-only preview |

## Add-on sensor box

`pot_sensor_box.scad` is a separate part that slides down onto a rim expansion
rail, the same dovetail socket the shell offers. Its back is cut to the fluted
shell with 0.3 mm clearance. The SHT31-D (temperature/humidity) and BH1750
(light) each drop in through a narrow slot in the box top and rest on a holder
ledge inside the cavity; the opening is covered by the vented `pot_sensor_lid.scad`
(plug 0.3 mm undersize for a friction fit). The TCA9548A mux holder is merged
into the bottom of the module, its back face set just outside the rail stop
shelf so the module slides down freely. Sensor and soil leads pass through
holes in the shared floor straight into the bay.

## Mux bay side ports

The bay opens outward for the TCA9548A and has the cable outlets through its
side walls:

| Port | Wall | Size (mm) | Blank |
| --- | --- | --- | --- |
| Power in | -Y | 12 × 10 | `power_blank.scad` |
| Cable (two per wall) | both | 10 × 8 | `cable_blank.scad` |

Each blank has a 2.5 mm border around the slot and a 0.3 mm clearance plug.

## Shared rim mount

`mount.scad` defines the dovetail rail (`mount_rail`) and the matching slide-on
channel (`mount_socket_cut`). `mount_count` (default 2) places rails at 0° and
180°; set it to 0 for no rails or 1 for the mux-side rail only. Both the rail
and its stop shelf have 45° undersides, so they print upright without support.

## Dimensions

All values are millimetres and live at the top of the relevant file.

| Feature | Default |
| --- | --- |
| Liner footprint | 90 bottom → 120 top, 100 tall (conical nursery pot); customizable 75–95 bottom, 105–145 top, 80–130 tall |
| Shell | Round conical cavity, 1.5 radial clearance, 12-flute wavy outer extrusion, 3 mm lobe depth, 2.4 minimum wall |
| Bottom drain + liner standoffs | Ø34 drain, four Ø9 × 6 standoffs on a Ø64 ring |
| Dished underside | 4 mm raised center so the base never sits flat in runoff; prints upright without supports |
| Optional feet | Four Ø8 × 2.6 sockets in the dished base for the printable feet |
| Mux bay | 34 × 38 × 20 inside, for a 21.4 × 31.5 TCA9548A (HW-617) on 4 mm bosses; 45° underside chamfer from the shell |
| Mux bay ports | Power slot 12 × 10 on -Y; two 10 × 8 cable slots per wall |
| Add-on module | Sensor box 34 × 13 × 12 with top board slots and holder ledges, plus merged mux holder 34 × 38 × 20 inside; both on the rim expansion rail |
| Mount rails | Dovetail 20 × 4 mm, 14 tall, 0/1/2 rails, bottom fixed 18 mm below the rim, 45° chamfered underside and stop shelf |

## Customizing the liner size

| Variable | Default | Range | Meaning |
| --- | --- | --- | --- |
| `liner_base_d` | 90 | 75–95 | Outside diameter at the liner base |
| `liner_top_d` | 120 | 105–145 | Outside diameter at the liner rim |
| `liner_h` | 100 | 80–130 | Outside height of the liner |
| `mount_count` | 2 | 0–2 | Number of rim dovetail rails |

Measure the liner's outside bottom and top diameter and its outside height,
then render with those values, e.g.
`openscad -D liner_base_d=80 -D liner_top_d=110 -D liner_h=90 smart_pot.scad`.
The rail height and mux bay follow the rim automatically. Set
`-D mount_count=0` to print no rim rails.

## Print and assemble

```sh
bazel build //leaflab/enclosures/smart_pot:all
```

Print the pot upright (base on the bed) with PLA or PETG, three walls, 0.2 mm
layers. Nothing needs supports: the bay underside, the rim rail undersides and
the stop shelf are all 45° chamfers. Print the lid and any blanks flat, plate
down. If you want extra height off wet surfaces, print the four pegs in
`feet.scad` and glue them into the underside sockets.

1. (Optional) Glue the four printed feet into the underside sockets.
2. Drop the liner in and check that its rim sits above the shell and its base
   rests on the four interior standoffs.
3. Screw the TCA9548A onto the bay bosses with four M3 screws. Feed the main
   bus out the -Y power slot and the channel leads out the side cable slots,
   sliding a `cable_blank` into any slot you leave unused.
4. Slide the SHT31-D and BH1750 down through the top slots of the add-on sensor
   box until they rest on their holder ledges, thread their leads out the Ø4.5
   top exits, and press the vented lid into the opening.
5. Slide the sensor box down onto a rim expansion rail until it seats on the
   stop shelf. Thread the soil probe lead through the Ø6 top exit and drop the
   probe into the liner. Plug the sensor leads into the mux channel headers.
6. Run the main bus cable from the power slot to the controller board.

Check the fit of your actual nursery pot and TCA9548A before committing a long
print — the defaults assume the common 90/120 mm tapered pot and the 2×12 HW-617
board.

See [HOWTO.md](HOWTO.md) for the print, assembly, wiring, and troubleshooting walkthrough.

## Rendering

```sh
OPENSCAD=openscad ./render.sh
```

or, without a native OpenSCAD install, with the pinned WASM engine:

```sh
python3 render_preview.py <node> <openscad.js>
```

Re-render and commit the PNGs whenever a dimension changes.
