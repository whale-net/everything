# Perfboard breakout carrier

A junction box built around the 2 × 8 cm strip perfboards. The board is always
six through-hole rows wide with a column of larger surface pads (not drilled)
at each short end. Four separate 5.08 mm 4-way green screw blocks solder onto
it — two along the +Y hole row and two along the −Y hole row — and every one
of their sixteen pins lands on a perfboard hole. Each block faces a wall port,
so a new sensor is just another cable clamped into the next block.

The ESP32 lead enters a Ø6 hole in the −X wall and solders into the four bus
holes at the left end of the board. Unused ports take the friction-fit blank.

![Perfboard generator output: six holes wide, pads on the short ends](perfboard.png)

![Carrier body with the perfboard, four separate screw blocks and one sensor cable out](breakout-carrier.png)

![Carrier with its lid and one port blank lifted](breakout-carrier-lids.png)

![Bottom-side wiring: four bus rails, column jumpers and the ESP32 lead](perfboard-wiring.png)

![Bare carrier body](carrier-body.png)

## Parts

| File | Part | Notes |
| --- | --- | --- |
| `perfboard.scad` | Parametric strip-perfboard generator | 6 drilled rows, even column count following `board_l` (26 drilled columns + one pad column at each short end at 80 mm), 2.54 mm pitch; edit the top parameters for a different batch |
| `carrier_body.scad` | Carrier enclosure body | 92 × 40 × 22 inside at the default board (derived from board length + 12, width + 20), four board posts outboard of the last drilled column (clear of every solder joint) + corner guides, four 18 × 8 cable ports (two per long wall), Ø6 ESP32 lead entry |
| `carrier_lid.scad` | Friction-fit lid | Plain lid, plug up for printing |
| `port_blank.scad` | Cable-port blanking lid | Friction-fit; print one per unused port |
| `carrier_lib.scad` | Shared library | Dimensions, `carrier_body()`, `port_blank()`, bus-row constants |
| `family.scad` | Assembly preview | Body, perfboard, block mocks, cables, lid and blanks (`-D show_lids=false` / `-D show_wires=false`) |
| `wiring.scad` | Bottom wiring diagram | Solder-side view of the perfboard with the bus rails, column jumpers and ESP32 lead |

## Parameters

All dimensions in mm. The board size lives in `perfboard.scad` and is shared by
the perfboard, carrier body and lid; posts, guides, ears and the cavity follow
it. The perfboard always has six hole rows and an even column count so the
blocks stay on holes; ports and blanks are fixed size.

| Model(s) | Variable | Default | Range `[min:step:max]` | Meaning |
| --- | --- | --- | --- | --- |
| `perfboard`, `carrier_body`, `carrier_lid` | `board_l` | 80 | `73.5:0.5:100` | Perfboard length along the columns |
| `perfboard`, `carrier_body`, `carrier_lid` | `board_w` | 20 | `16:0.5:30` | Perfboard width across the six hole rows |

`port_blank` has no adjustable size.

## Layout

| Feature | Value |
| --- | --- |
| Perfboard | 20 × 80 × 1.6 mm, underside 4 mm above the floor; hole rows at y = ±1.27, ±3.81, ±6.35; hole columns at x = ±1.27 … ±31.75; pad columns at x = ±34.29 |
| Screw blocks | 4 × separate KF301 4-way 5.08 mm (20.6 × 10.0 × 10.2 mm), one pair at x = ±21.59 on each long edge; pin rows on the y = ±6.35 hole rows, all 16 pins on hole columns |
| Cable ports | 4 × 18 × 8 mm, two in each long wall at x = ±21.59, 11.9 mm above the floor, 8.6 mm bend gap between block and wall |
| ESP32 lead | Ø6 entry in the −X wall at y = 0, level with the block wire entries |
| Blanks | 19.5 × 14 mm plate with a 0.3 mm clearance plug into the port |
| Enclosure | 96.8 × 44.8 × 23.8 mm outer, walls/floor/lid 2.4/1.8/1.8 mm |

## Bottom wiring (independent holes)

The perfboard holes are not connected, so the four blocks are daisy-chained on
the solder side into four bus rails. Each block's four poles run left to right
as **V, GND, SDA, SCL**; the four middle hole rows carry the rails:

| Row (y, mm) | Bus | Pin columns (mm) |
| --- | --- | --- |
| +3.81 | V | −29.21, −24.13, −19.05, −13.97, +13.97, +19.05, +24.13, +29.21 |
| +1.27 | GND | same eight columns, one hole per block pair |
| −1.27 | SDA | same eight columns |
| −3.81 | SCL | same eight columns |

1. **Column jumpers:** for each of the eight pin columns, solder one short
   wire on the underside from the +Y block's pin hole (y = +6.35) straight
   down the column to the −Y block's pin hole (y = −6.35). The wire passes
   through all four middle rows — solder it only at its own signal's rail row.
2. **Bus rails:** lay one wire along each of the four middle rows from
   x = −31.75 to x = +29.21 and solder it at every column jumper hole.
3. **ESP32 lead:** solder the four wires into the rail holes at x = −31.75
   (V +3.81, GND +1.27, SDA −1.27, SCL −3.81). Because the holes are plated
   through, the lead can be soldered on the top side and still reach the
   bottom rails.
4. The two pad columns at x = ±34.29 stay free as test points.

`wiring.scad` renders this layout bottom-up; change `show_wires` / `show_board`
to toggle the diagram.

## Print and assemble

```sh
bazel build //leaflab/enclosures/breakout_carrier:all
```

Print in PLA or PETG: the body bottom-down, the main lid and blanks plug-up, no
supports.

1. Solder the four blocks along the perfboard's ±6.35 hole rows and wire the
   underside as above.
2. Drop the board into the body — it rests on the four posts between the
   corner guides, block wire faces toward the ports.
3. Feed the ESP32 lead through the Ø6 hole and solder it to the four rail
   holes.
4. Press the main lid on. Clamp a sensor cable into a block, press a blank
   into each unused port.

To fit a different perfboard or block batch, edit the values at the top of
`carrier_lib.scad` (and `perfboard.scad` to match the board model).
