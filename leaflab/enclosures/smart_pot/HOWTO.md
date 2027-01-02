# Smart-pot how-to manual

This is the build and wiring walkthrough for the smart pot and its fused bottom
sensor box. Read it once before printing, then follow the steps in order.

## What you need

**Printed parts** (`bazel build //leaflab/enclosures/smart_pot:all`):

- `smart_pot.stl` — outer shell, mux bay with side ports, and optional rim
  expansion rails
- `pot_sensor_box.stl` — add-on module that slides onto a rim rail: sensor box plus merged mux holder
- `pot_sensor_lid.stl` — vented friction-fit lid for the sensor box
- `cable_blank.stl` — optional blank for an unused cable slot
- `power_blank.stl` — optional blank for the power-in slot
- `feet.stl` — optional glue-in feet

**Hardware:**

- 90/120 mm tapered dark nursery pot liner, or one you measured: outside
  bottom diameter (`liner_base_d`, 75–95 mm), outside top diameter
  (`liner_top_d`, 105–145 mm) and outside height (`liner_h`, 80–130 mm)
- TCA9548A I2C mux breakout (HW-617, 2×12 header) and 4 × M3 screws
- SHT31-D temperature/humidity breakout
- BH1750 light-sensor breakout
- Optional capacitive soil-moisture probe
- ESP32 / sensorboard, jumper wires, and the PSU you are already using
- 4 × foot pegs if you want extra clearance off wet surfaces

## 1. Print

![The printed smart-pot shell with fluted sides, mux bay, and rim mount rails](smart-pot.png)

Print the shell upright, base on the bed, in PLA or PETG at 0.2 mm layers with
three walls. No supports are needed: the dished underside, the mux bay
underside, the rim rail undersides and the rail stop shelf are all 45°
chamfers. Print the lid and any blanks flat, plate down, plug up.

Set `mount_count=0` on the model page if you want no rim rails.

The assembled result should look like this:

![Assembly preview: mux in its bay, sensors in the fused box, soil probe, leads to the controller board](smart-pot-preview.png)

## 2. Prepare the pot

![Top-down view: round liner cavity, bottom drain, and four liner standoffs](smart-pot-inside.png)

![Underside: dished base, drain hole, and the four optional foot sockets](smart-pot-bottom.png)

0. If your liner is not the default 90/120 × 100 mm pot, measure it across the
   outside at the flat base, across the outside at the rim, and from base to
   rim, then re-render the pot with those values (see the parameter table in
   [README.md](README.md#customizing-the-liner-size)).
1. Drop the nursery pot liner straight into the shell. Its base should rest on
   the four interior standoffs, leaving a 6 mm air and water gap under it. The
   shell's bottom drain hole lines up under the center.
2. If you printed the optional feet, glue the four pegs into the sockets on the
   dished underside (check the feet point down before the glue sets).
3. Confirm the liner rim sits above the shell rim, and that the pot's dished
   base rocks flat on its outer rim, not in the middle.

Water drains out the liner, runs under the standoffs, and leaves through the
central Ø34 hole. The dished exterior (and feet) keep the bottom out of any
puddle.

## 3. Load the mux

![The mux bay: power-in slot on the -Y wall, two cable slots on each side wall](smart-pot-mux-bay.png)

1. Screw the TCA9548A onto the four bosses in the side bay with M3 screws
   (the 2.8 mm pilots self-tap).
2. Feed the main bus (VIN GND SDA SCL) out through the 12 × 10 mm power slot on
   the -Y wall.
3. Feed the channel jumper leads out through the 10 × 8 mm cable slots on
   either side wall. Slots you do not use get a `cable_blank` (and the power
   slot a `power_blank`) pressed in; the plug is 0.3 mm undersize for a
   friction fit.

## 4. Load the add-on sensor box

![The add-on sensor box with the SHT31-D and BH1750 inside and the vented lid lifted off](smart-pot-sensor-box.png)

The add-on module slides down a rim expansion rail and carries both the sensor
box and the TCA9548A mux holder under it. With it off the pot, facing its open
front toward you:

| Position | Board | Lead exit |
| --- | --- | --- |
| Box left | SHT31-D (12 × 10) | Ø4.5 top exit |
| Box right | BH1750 (13.9 × 10.5) | Ø4.5 top exit |
| Box centre | Soil-probe cable | Ø6 top exit |

1. Slide the SHT31-D and BH1750 boards down through their slots in the box top
   until each sits on its holder ledge, component faces outward.
2. Thread each sensor lead out its Ø4.5 top exit; the leads run down the shell
   to the mux bay.
3. Thread the soil-probe cable through the Ø6 top exit and stand the probe in
   the liner.
4. Press the vented lid into the opening, plate flush with the box face.
5. Screw the TCA9548A onto the four bosses in the lower mux holder.
6. Slide the module down onto a rim expansion rail until it seats on the stop
   shelf, and feed the main bus out the power slot.

## 5. Wire it up

1. Plug the SHT31-D and BH1750 leads into the mux channel headers:
   - Channel 0 (SD0/SC0) → SHT31-D
   - Channel 1 (SD1/SC1) → BH1750
   - Channel 2/3 → spare / future elevated light sensor
2. The soil probe is analog: it does **not** go to the I2C mux. Run its lead to
   an ADC-capable pin on the ESP32.
3. Run the main bus cable from the power slot out to the ESP32 board.
4. Power the mux and scan the I2C bus: the mux answers at its base address
   (0x70 by default; A0–A2 set the address), and the sensors answer behind
   their selected channel.

The rim rails are left empty for future accessories such as the chopstick
light-sensor holder.

## 6. Daily use

- Water the liner pot, not the shell. Runoff flows under the liner and out the
  bottom drain; the sensor box sits above the bench and off the runoff.
- The SHT31-D needs air exchange; keep the vented lid clear.
- The BH1750 reads the light at the pot side. Move it to an elevated holder on
  a rim rail when the light sensor needs the canopy reading.

## Troubleshooting

- **Lid won't stay in:** check that no brim or elephant foot shrank the plug;
  add a strip of tape to the plug side.
- **Mux bay slots tight:** file the slot edges or lower `blank_clearance` in
  `ports.scad` to 0.2 for a looser blank.
- **No mux on the bus:** confirm VIN and GND at the power slot and that A0–A2
  are strapped as you expect.
- **Humidity reads high:** water got into the sensor box; dry it and check the
  lid vents and the box top exits are clear.
