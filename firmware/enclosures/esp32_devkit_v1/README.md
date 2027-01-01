# ESP32 DevKit V1 snap-fit enclosure

A screwless, two-piece FDM enclosure for the **30-pin DOIT ESP32 DevKit V1 footprint**, sized as a starting point for USB-C clones. The [reference board in the CircuitState guide](https://www.circuitstate.com/tutorials/getting-started-with-espressif-esp32-wifi-bluetooth-soc-using-doit-esp32-devkit-v1-development-board/) uses **Micro-USB**; the enclosure opening does not change the connector on the board. The 36-pin board is longer and is not covered by the default model.

![Assembled CAD render showing the front USB opening and right-side wire exit](assembled.png)

![CAD render of the base and upside-down lid in their print orientations](print-layout.png)

![CAD render showing a nominal 30-pin ESP32 DevKit V1 USB-C clone seated in the base and under a translucent lid](board-in-case.png)

## Check your board first

| Feature | Default model |
| --- | --- |
| Bare PCB (length × width × thickness) | 51.5 × 28.5 × 1.6 mm, with 1.0 mm per side and 1.4 mm per end of clearance (the rim ring needs the side slack) |
| Soldered header tails below PCB | 4.8 mm tails; 5.2 mm of space to the floor |
| Component-side height | 17.2 mm to the roof; measure any connected jumpers, including the wire bend |
| Front USB passage | 13 × 6.5 mm, centered left-to-right and 1.65 mm above the PCB top |
| Right wire passage | 12 × 6 mm, centered 6.7 mm above the PCB top |

“Right” means looking down at the component side with USB toward you. The USB passage is sized for the **cable overmold**, not just the plug itself. The CAD fit check uses a 12 × 5.5 mm cable-end gauge (and an 11 × 5 mm wire gauge for the side slot). Compare your connector position and check you can fully seat your specific cable, especially if it has a thick or right-angle housing. Measure the PCB without the USB shell. Measure and tune the parameters in `enclosure.scad` rather than scaling the entire STL.

## Latching

The lid is held by an internal perimeter tongue that drops into the base, so the halves can't slide or rotate. Four concealed cantilever tabs on the base tongue snap into pockets in the lid wall; there are no external arms. To open, unplug USB and push a 2 mm pin through the four small release holes in the sides to flex each tab inward, then lift the lid. Two shallow reliefs cut into the USB end of the base rim take a blade if the lid is still tight.

All fit gaps live in the `/* [Tolerance] */` block at the top of `enclosure.scad`, so they show up in the OpenSCAD Customizer: `pcb_clearance` (per board edge), `pin_clearance` (under the header tails), `tongue_gap` (lid wall to tongue), `pocket_clearance` (barb pocket) and `latch_clearance` (beside the tabs). Tune those instead of scaling the STL.

## Print and assemble

```sh
bazel build //firmware/enclosures/esp32_devkit_v1:base //firmware/enclosures/esp32_devkit_v1:lid
bazel test //firmware/enclosures/esp32_devkit_v1:fit_test
```

Import `bazel-bin/firmware/enclosures/esp32_devkit_v1/base.stl` and `lid.stl` from the same directory into your slicer. Alternatively, open `base.scad` and `lid.scad` directly in OpenSCAD, render (F6), and export each STL. The base is already floor-down and the lid is roof-down. Start with PETG, a 0.4 mm nozzle, 0.2 mm layers, three walls, and supports off. Check in the slicer that the thin tab slots in the base rim stay open; don't fill them with a brim.

1. With power disconnected, drop the PCB onto the four end shelves, USB toward the smaller notch, component side **up**. The USB opening is centred 1.65 mm above the PCB top, so a flipped board puts the connector about 5 mm below the opening. Verify that it sits flat and no soldered pin touches the floor.
2. Attach the GPIO wires and lay them into the right-hand notch. Lower the lid straight down; the perimeter tongue aligns the halves and the four internal tabs snap into their pockets. Neither the lid nor the wires should push on the header pins.
3. Verify the lid holds with a gentle pull and that USB seats fully without moving the PCB. To reopen, unplug USB, push a 2 mm pin through the release holes in the sides to flex each tab inward, then lift the lid.

The Bazel test checks for overlap between the assembled shells below and above the seam (including the latch tongue in its pockets), a nominal PCB/header envelope, and plug/wire gauges. The renders show CAD geometry, not a test print. Confirm snap feel, cable fit, and clearances on your actual board and printer before printing multiples.
