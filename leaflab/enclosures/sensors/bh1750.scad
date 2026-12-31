// GY-302 — BH1750 ambient light sensor breakout (5-pin board).
//
// The light sensor already wired into //leaflab/sensorboard. GY-302 is
// 13.9 x 10.5 x 1.6 mm; the 5-pin header (5 x 2.54 = 10.16 mm span) only fits
// the 13.9 mm edge, with the BH1750 optical window at the opposite end.
//
// Placement: the optical window must see daylight, not a dark cavity. Put it
// behind a clear window or an open hole in the enclosure lid, facing the light
// source, and keep it out of the shadow of overhangs and cable runs. The
// BH1750 has a cosine-corrected response, so aiming matters more than gap size.

/* [Header] */
pins = true;          // false = bare board
pins_side = "top";    // "top" = header on component face; "bottom" = flipped, posts down

/* [Quality] */
$fn = 32;

pcb_w = 13.9;   // X: long edge, carries the header
pcb_l = 10.5;   // Y: depth, optics at the +Y end
pcb_t = 1.6;

header_n = 5;
pitch = 2.54;
header_inset = 1.27;

// BH1750 optical window: 3.0 x 3.0, +Y end, centred.
win = 3.0;
win_x = pcb_w / 2;
win_y = pcb_l - 4.0;

// Silkscreen order at the header: VCC GND SCL SDA ADD.
pin_names = ["VCC", "GND", "SCL", "SDA", "ADD"];

module pin_header(n = 5, side = "top") {
    for (i = [0 : n - 1])
        translate([i * pitch, 0, 0]) {
            // Local origin is the PCB component face (z = 0); the PCB body
            // runs down to z = -pcb_t. Pins are drawn only where they are
            // visible, so no gold geometry sits inside the board or insulator.
            if (side == "top") {
                // Insulator on the component face, 6 mm post up, 3 mm tail
                // poking 1.4 mm below the 1.6 mm PCB.
                color("gold") translate([-0.32, -0.32, 2.5]) cube([0.64, 0.64, 6.0]);
                color("gold") translate([-0.32, -0.32, -3.0]) cube([0.64, 0.64, 1.4]);
                color("dimgray") translate([-1.27, -1.27, 0]) cube([2.54, 2.54, 2.5]);
            } else {
                // Flipped header: insulator under the PCB, 6 mm post down,
                // 3 mm solder tail poking 1.4 mm above the component face.
                color("gold") translate([-0.32, -0.32, -10.1]) cube([0.64, 0.64, 6.0]);
                color("gold") translate([-0.32, -0.32, 0]) cube([0.64, 0.64, 1.4]);
                color("dimgray") translate([-1.27, -1.27, -4.1]) cube([2.54, 2.54, 2.5]);
            }
        }
}

module bh1750_board(pins = true, pins_side = "top") {
    color("darkgreen")
        cube([pcb_w, pcb_l, pcb_t]);

    // BH1750 package with its clear optical window.
    color("white")
        translate([win_x - win / 2, win_y - win / 2, pcb_t])
            cube([win, win, 1.2]);

    // Pin-1 marker beside the header.
    translate([1.0, header_inset + 2.1, pcb_t])
        cylinder(d = 1.2, h = 0.2, $fn = 16);

    if (pins)
        translate([pcb_w / 2 - (header_n - 1) * pitch / 2, header_inset, pcb_t])
            pin_header(header_n, pins_side);
}

bh1750_board(pins = pins, pins_side = pins_side);
