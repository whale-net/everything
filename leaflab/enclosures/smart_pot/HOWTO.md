# Smart-pot how-to manual

This is the build and wiring walkthrough for the smart pot and its clip-on
sensor housing. Read it once before printing, then follow the steps in order.

## What you need

**Printed parts** (`bazel build //leaflab/enclosures/smart_pot:all`):

- `smart_pot.stl` — outer shell, mux bay, and the two rim mount rails
- `sensor_clip.stl` — clip-on housing for the local sensors and cable exits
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
- A chopstick (only when the future elevated-light holder is added)
- 4 × foot pegs if you want extra clearance off wet surfaces

## 1. Print

![The printed smart-pot shell with fluted sides, mux bay, and rim mount rails](smart-pot.png)

Print everything upright in PLA or PETG at 0.2 mm layers with three walls. No
supports are needed: the dished underside slopes up toward the center, and the
clip's dovetail channel is open top and bottom.

Rim-down (top of the pot on the bed) is the other way to print the shell: the
mux bay's roof and its opening lip are ramped at 45°, so the bay prints
unsupported. Only the liner cavity's floor, a wide horizontal span, still needs
support in that orientation.

Check in the slicer that the clip's dovetail channel on the back is open and
that the two sensor nooks face outward. The clip back is cut 0.3 mm larger than
the pot shell so it slides onto the fluted wall without scraping.

## 2. Prepare the pot

![Top-down view: round liner cavity, bottom drain, and four liner standoffs](smart-pot-inside.png)

![Underside: dished base, drain hole, and the four optional foot sockets](smart-pot-bottom.png)

0. If your liner is not the default 90/120 × 100 mm pot, measure it across the
   outside at the flat base, across the outside at the rim, and from base to
   rim, then re-render both the pot and the clip with those values (see the
   parameter table in [README.md](README.md#customizing-the-liner-size)).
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

1. Screw the TCA9548A onto the four bosses in the side bay with M3 screws
   (the 2.8 mm pilots self-tap).
2. Feed the main bus (VIN GND SDA SCL) through the Ø6 hole in the bay floor.
   Feed the channel jumpers through the four Ø4.2 holes on the opposite wall.
   The optional soil probe lead goes through the center Ø6 floor hole.
3. Leave the bay opening clear until the clip is on; the sensor plugs route
   through it.

## 4. Load the sensor clip

![The clip housing: two open-front sensor nooks, roof, and floor cable exits](sensor-clip.png)

With the clip off the pot, facing its two open nooks toward you:

| Nook | Sensor | Nook size | Cable exit |
| --- | --- | --- | --- |
| Left | SHT31-D (VIN GND SCL SDA) | 14 × 12 mm | Ø4.5 floor hole |
| Right | BH1750 (VCC GND SCL SDA ADD) | 17 × 13 mm | Ø4.5 floor hole |
| Center | Soil-probe cable | — | Ø6 floor hole |

1. Seat the SHT31-D and BH1750 boards in their nooks, component faces pointing
   outward, and thread each lead out its own Ø4.5 floor hole.
2. Thread the soil-probe cable (if used) through the center Ø6 hole. The probe
   is analog — it does **not** go to the I2C mux; it runs to an ADC-capable pin
   on the ESP32. The clip only carries its cable.
3. Let the leads hang a few centimeters out of the clip floor exits.

## 5. Clip it on and wire it up

![The clip seated on the mux-side rim rail directly above the mux bay](smart-pot-clip.png)

1. Hold the clip above the mux-side rail (the rail at 0° directly above the
   bay) with its dovetail channel on the back aligned over the rail.
2. Slide the clip downward until its bottom rests on the rail's stop shelf. It
   should sit against the fluted shell with a small uniform gap, and the sensor
   fronts should face outward.
3. Plug the SHT31-D and BH1750 leads into the mux channel headers on the board
   below:
   - Channel 0 (SD0/SC0) → SHT31-D
   - Channel 1 (SD1/SC1) → BH1750
   - Channel 2/3 → spare / future elevated light sensor
4. Power the mux and scan the I2C bus: the mux answers at its base address
   (0x70 by default; A0–A2 set the address), and the sensors answer behind
   their selected channel.

The clip slides off upward if you need to reconnect a lead; the second rail at
180° is left empty for the future chopstick light-sensor holder.

## 6. Daily use

- Water the liner pot, not the shell. Runoff flows under the liner and out the
  bottom drain; sensors stay in their roofed nooks off the shell surface.
- The SHT31-D needs air exchange; keep the liner rim from pressing against the
  clip's front opening.
- The BH1750 reads the light at the pot side. When the elevated holder is added,
  slide it onto the opposite rail, stand a chopstick in it, and move the light
  sensor to the top so the reading reflects the canopy rather than the side of
  the pot.

## Troubleshooting

- **Clip won't slide on:** check the back cut — the clip must be printed without
  supports and without elephant-foot compensation shrinking the channel; remove
  any brim from the dovetail.
- **Clip rattles:** reprint the clip slightly tighter by lowering
  `mount_clearance` in `mount.scad` (for example 0.25), or add a small tape shim
  on the rail.
- **No mux on the bus:** confirm VIN and GND at the Ø6 main-bus exit and that
  A0–A2 are strapped as you expect.
- **Humidity reads high:** water got into the clip or the liner is sitting too
  close to the nook; dry the clip and check that the roof overhang faces up and
  the floor drain slots are clear.
