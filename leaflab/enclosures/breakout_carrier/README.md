# Perfboard breakout carrier

A junction box for the 2 × 8 cm strip perfboards: the ESP32 lead comes in
through the -X wall and solders to the board's free half, and four 5.08 mm
4-way screw blocks soldered along the board's +Y row hand the I2C bus to up to
four sensor enclosures. Each block lines up with a wall port, so a new sensor
is just another cable clamped into the next block — no rewiring.

![Perfboard generator output: six drilled rows with a row of surface pads along each long edge](perfboard.png)

![Carrier body with the perfboard, four screw blocks and one sensor cable out](breakout-carrier.png)

![Carrier with its lid and one port blank lifted](breakout-carrier-lids.png)

![Bare carrier body](carrier-body.png)

## Parts

| File | Part | Notes |
| --- | --- | --- |
| `perfboard.scad` | Parametric strip-perfboard generator | 6 drilled rows + a row of larger surface pads (not drilled) along each long edge, 28 columns at 2.54 mm; set the board size and hole counts at the top to match a different batch |
| `carrier_body.scad` | Carrier enclosure body | 92 × 34 × 22 inside, four board posts + corner guides, four 18 × 8 cable ports, Ø6 ESP32 lead entry |
| `carrier_lid.scad` | Friction-fit lid | Plain lid, plug up for printing |
| `port_blank.scad` | Cable-port blanking lid | Friction-fit; print one per unused port |
| `carrier_lib.scad` | Shared library | Dimensions, `carrier_body()`, `port_blank()` |
| `family.scad` | Preview layout | Body, perfboard, block mocks, cable runs, lid and blanks (`-D show_lids=false` / `-D show_wires=false`) |

## Layout

| Feature | Value |
| --- | --- |
| Perfboard | 20 × 80 × 1.6 mm, board underside 4 mm above the floor |
| Terminal blocks | 4 × KF301 4-way 5.08 mm (20.6 × 10.0 × 10.2 mm), abutting along the board's +Y half, pin row on the +Y through-hole row |
| Cable ports | 4 × 18 × 8 mm in the +Y wall, centres 20.6 mm apart, 11.9 mm above the floor, ~10.7 mm of bend gap between block and wall |
| ESP32 lead | Ø6 entry in the -X wall, level with the block wire entries |
| Blanks | 19.5 × 14 mm plate with a 0.3 mm clearance plug into the port |
| Enclosure | 96.8 × 38.8 × 23.8 mm outer, walls/floor/lid 2.4/1.8/1.8 mm |

The block pins land on the +Y through-hole row; their X spacing is 5.08 mm on
the 2.54 mm grid, so solder short jumpers from the pins to the nearest holes
(or drill clearance under the pins) and daisy-chain V, GND, SCL and SDA across
the four blocks on the perfboard.

## Print and assemble

```sh
bazel build //leaflab/enclosures/breakout_carrier:all
```

Print the body bottom-down, the main lid and blanks plug-up, no supports.

1. Solder the four blocks along the perfboard's +Y half (pin row on the +Y
   through-hole row) and jumper each block's pins to the shared V / GND / SCL
   / SDA pads.
2. Drop the perfboard into the body — it rests on the four posts between the
   corner guides, with the block wire faces toward the ported +Y wall.
3. Feed the ESP32 4-wire lead through the Ø6 hole in the -X wall and solder it
   to the board's free half.
4. Press the main lid on. Clamp a sensor cable into the next free block and
   press a blank into each unused port.

To fit a different perfboard or block batch, edit the values at the top of
`carrier_lib.scad` (and `perfboard.scad` to match the board model).
