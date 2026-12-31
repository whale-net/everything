# Sensor breakout models

Rough OpenSCAD mannequins of the sensor boards on the LeafLab sensorboard, one
file per board. They exist so an enclosure can be built around the real parts —
they are **not** dimensioned to datasheet tolerance, and every board has a
batch-dependent pin order. Check the silkscreen on what you actually received
before you cut a footprint.

Each file is self-contained: it has no includes, and its last line is the
standalone render. To place a board inside an enclosure model, `use` it and
call the board module — the standalone render is not executed by `use`.

```scad
use <sensors/sht31d.scad>

translate([10, 20, floor_t]) sht31d_board(pins = false);
translate([10, 20, floor_t]) sht31d_board(pins = true, pins_side = "bottom");
```

## Boards

| File | Board | PCB (mm) | Header | Notes |
| --- | --- | --- | --- | --- |
| `sht31d.scad` | GY-SHT31-D temp/humidity | 12 × 10 × 1.6 | 4-pin, bottom long edge, VIN GND SCL SDA | 4-pin purple board; other GY-SHT31-D variants are 6-pin and larger |
| `ccs811.scad` | CJMCU-811 eCO2/TVOC | 21 × 15 × 1.6 | 6-pin, bottom long edge, VCC GND SCL SDA WAK INT | some batches are 8-pin with RST/ADD |
| `tca9548a.scad` | TCA9548A I2C mux (HW-617) | 31.5 × 21.4 × 1.6 | 2 × 12-pin, both long edges | M3 holes, diagonal corners; A0–A2 are header pins |
| `soil_moisture.scad` | Capacitive soil moisture v2.0 (HW-390) | 23 × 98 × 1.6 | 3-pin, top edge, GND VCC AOUT | single blade, no fork; keep-dry line scored at 31 mm |
| `bh1750.scad` | GY-302 ambient light | 13.9 × 10.5 × 1.6 | 5-pin, bottom long edge, VCC GND SCL SDA ADD | the light sensor already in `//leaflab/sensorboard` |

Boards sit on the XY plane with the component face toward +Z, so a board is
dropped onto an enclosure floor at `z = floor`.

## Header options

Every model takes two parameters:

- `pins = true | false` — solder the 2.54 mm header or leave the board bare.
- `pins_side = "top" | "bottom"` — where that header sits. `"top"` is the
  factory orientation: insulator on the component face, 6 mm posts up, 3 mm
  tails poking 1.4 mm below the PCB. `"bottom"` is a flipped header: insulator
  under the PCB, 6 mm posts down, 3 mm solder tails poking 1.4 mm above the
  component face.

`"bottom"` is the one to use when the board hangs under a lid, or when the
enclosure floor is a socket that should accept pins from below.

## Placement: what the enclosure has to give each sensor

An enclosure that is correct for the electronics is usually wrong for the
sensors. The three air sensors need *moving* air, the light sensor needs
light, and the soil probe needs to leave the box.

- **SHT31-D (temperature/humidity).** The DFN aperture at the end opposite the
  header is the only path to the element. Put a vent directly over that end,
  and keep the board away from the ESP32 and any LDO — self-heating reads as a
  few degrees of false temperature and a few points of false low RH. A slotted
  seam is not enough: humidity needs air exchange, so use an open louver or a
  mesh-covered hole of at least a few mm.
- **CCS811 (CO2/eCO2/TVOC).** Vent over the silver metal lid near board centre.
  Standalone, it measures the enclosure interior, which goes stale within
  minutes; give it a real opening, ideally with the board near it rather than
  at the back of the box, and keep the opening out of direct airflow from a
  fan if you want a room-average reading.
- **BH1750 (light).** The optical window at the header-opposite end must see
  daylight. Put it behind a clear window or an open hole in the lid facing the
  light source, and clear of overhangs, cable runs, and the case's own shadow.
  The response is cosine-corrected, so a small window aimed properly beats a
  large one that is partly shaded.
- **Capacitive soil moisture.** The white silkscreen line ~31 mm from the top
  edge is the maximum soil/water line. The electronics and header above it must
  stay dry, so either the blade exits the enclosure floor through a gasket or
  the electronics live in a pot-top housing above the soil. Do not seal the
  probe into a chamber with the air sensors — it will saturate the humidity
  reading.
- **TCA9548A mux.** No air-sensitive part; it only needs clearance for both
  12-pin rows and short jumpers to the four sensor ports. Put it beside the
  ESP32 in the body of the box, not near a vent, and keep the channel buses
  short.

## Alignment checks

Each model puts the parts where the board does, not where it is convenient:

- Components sit on the +Z face at their real footprint position; headers are
  on the -Y edge of the PCB per the table above.
- Every header fits its edge: N pins at 2.54 mm pitch plus 2.54 mm of plastic
  end-to-end must fit the PCB width. This is why the SHT31's 4-pin header is on
  the 12 mm edge and the BH1750's 5-pin header (10.16 mm span) is on the 13.9 mm
  edge, not the 10 mm one.
- Air sensors put their sensing element opposite the header: the SHT31 DFN at
  the +Y end, the CCS811 lid at board centre away from its 6-pin row, the
  BH1750 window at the +Y end.
- Mounting holes clear the pin rows and the parts: the TCA9548A's M3 holes are
  inset 4.5 mm so they do not sit under the 2.54 mm insulator, and the SHT31's
  Ø3 hole and two Ø1 strap holes are placed clear of the DFN.
- Pins are drawn only where they are visible — no gold geometry inside the PCB
  or the insulator — so preview renders stay clean.

These are still approximations read off vendor photos and module specs, not
measurements of your specific boards.

## Rendering

The PNGs beside each model are rendered from it:

```sh
OPENSCAD=openscad ./render.sh   # or point at an extracted AppImage
```

Each board renders three ways — `-no-pins.png`, `-pins-top.png`,
`-pins-bottom.png` — at the camera in `render.sh`. If a dimension changes,
re-run and commit the new PNGs with it.
