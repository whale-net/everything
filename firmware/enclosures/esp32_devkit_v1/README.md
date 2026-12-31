# ESP32 DevKit V1 snap-fit enclosure

A screwless, two-piece FDM enclosure for the **30-pin DOIT ESP32 DevKit V1 footprint**, sized as a starting point for USB-C clones. The [reference board in the CircuitState guide](https://www.circuitstate.com/tutorials/getting-started-with-espressif-esp32-wifi-bluetooth-soc-using-doit-esp32-devkit-v1-development-board/) uses **Micro-USB**; the enclosure opening does not change the connector on the board. The 36-pin board is longer and is not covered by the default model.

![Assembled CAD render showing the front USB opening and right-side wire exit](assembled.png)

![CAD render of the base and upside-down lid in their print orientations](print-layout.png)

![CAD render showing a nominal 30-pin ESP32 DevKit V1 USB-C clone seated in the base and under a translucent lid](board-in-case.png)

## Check your board first

| Feature | Default model |
| --- | --- |
| Bare PCB (length × width × thickness) | 51.5 × 28.5 × 1.6 mm, with 0.4 mm clearance per edge |
| Soldered header tails below PCB | 4.8 mm to the floor; allow at least 0.4 mm clearance |
| Component-side height | 17.2 mm to the roof; measure any connected jumpers, including the wire bend |
| Front USB passage | 17 × 9 mm, centered left-to-right and 1.65 mm above the PCB top |
| Right wire passage | 25 × 8.4 mm, centered 6.7 mm above the PCB top |

“Right” means looking down at the component side with USB toward you. The USB passage is sized for the **cable overmold**, not just the plug itself. The CAD fit check uses a 16 × 8 mm cable-end gauge. Compare your connector position and check you can fully seat your specific cable, especially if it has a thick or right-angle housing. Measure the PCB without the USB shell; check for bare PCB at the four keeper locations, about 10.5 mm either side of center at each short edge. If your clone puts a component there, relocate `keepers_x` or change the keeper dimensions in `enclosure.scad` before printing. Measure and tune the parameters there rather than scaling the entire STL.

## Print and assemble

```sh
bazel build //firmware/enclosures/esp32_devkit_v1:base //firmware/enclosures/esp32_devkit_v1:lid
bazel test //firmware/enclosures/esp32_devkit_v1:fit_test
```

Import `bazel-bin/firmware/enclosures/esp32_devkit_v1/base.stl` and `lid.stl` from the same directory into your slicer. Alternatively, open `base.scad` and `lid.scad` directly in OpenSCAD, render (F6), and export each STL. The base is already floor-down and the lid is roof-down. Start with PETG, a 0.4 mm nozzle, 0.2 mm layers, three walls, and supports off. Check in the slicer that the gaps beside both clips stay open; don't fill them with a brim.

1. With power disconnected, drop the PCB onto the four end shelves, USB toward the smaller notch. Verify that it sits flat and no soldered pin touches the floor. The lid's fingers capture the PCB edges; the snap load does not go through the pins.
2. Attach the GPIO wires and lay them into the right-hand notch. Lower the lid straight down until both clips snap into their pockets. Neither the lid nor the wires should push on the header pins.
3. Verify both clips hold with a gentle pull and that USB seats fully without moving the PCB. To reopen, unplug USB, flex the bottom of each clip **outward** just enough to clear its pocket, then lift the lid. Check for binding or whitening on the clips before repeating.

The Bazel test checks for overlap between the assembled shells, a nominal PCB/header envelope, and plug/wire gauges. The renders show CAD geometry, not a test print. Confirm snap feel, cable fit, and clearances on your actual board and printer before printing multiples.
