// GY-302 — BH1750 ambient light sensor breakout (5-pin board).
//
// The light sensor already wired into //leaflab/sensorboard. GY-302 is
// 13.9 x 10.5 x 1.6 mm with a 5-pin header on the short edge and the BH1750
// optical window at the opposite end.
//
// Placement: the optical window must see daylight, not a dark cavity. Put it
// behind a clear window or an open hole in the enclosure lid, facing the light
// source, and keep it out of the shadow of overhangs and cable runs. The
// BH1750 has a cosine-corrected response, so aiming matters more than gap size.

/* [Variant] */
pins = true;

/* [Quality] */
$fn = 32;

pcb_w = 10.5;   // X, short edge carries the header
pcb_l = 13.9;   // Y, optics at the +Y end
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

module pin_header(n = 5) {
    for (i = [0 : n - 1]) {
        translate([i * pitch, 0, 0]) {
            // Insulator sits on the component face; the solder tail drops
            // through the PCB below it.
            color("gold")
                translate([-0.32, -0.32, -3.0])
                    cube([0.64, 0.64, 3.0 + 2.5 + 6.0]);
            color("dimgray")
                translate([-1.27, -1.27, 0])
                    cube([2.54, 2.54, 2.5]);
        }
    }
}

module bh1750_board(pins = true) {
    color("darkgreen")
        cube([pcb_w, pcb_l, pcb_t]);

    // BH1750 package with its clear optical window.
    color("white")
        translate([win_x - win / 2, win_y - win / 2, pcb_t])
            cube([win, win, 1.2]);

    // Pin-1 marker beside the header.
    translate([1.0, 4.6, pcb_t])
        cylinder(d = 1.2, h = 0.2, $fn = 16);

    if (pins)
        translate([pcb_w / 2 - (header_n - 1) * pitch / 2, header_inset, pcb_t])
            pin_header(header_n);
}

bh1750_board(pins = pins);
