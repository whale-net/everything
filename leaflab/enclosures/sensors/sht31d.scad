// GY-SHT31-D — SHT31 temperature/humidity breakout (4-pin purple board).
//
// Amazon B0B5TN8LZB ships this 4-pin variant, NOT the larger 6-pin GY-SHT31-D.
// PCB 12 x 10 x 1.6 mm, header along the bottom long edge (4 pins at 2.54 mm
// fit the 12 mm edge, not the 10 mm one), sensor DFN at the top end opposite
// the header, mounting hole top-left.
//
// Placement: the DFN aperture is the only path to the sensing element. Put the
// enclosure vent directly over the top end (opposite the header) so the
// element sees room air and not the dead volume above the PCB.

/* [Header] */
pins = true;          // false = bare board
pins_side = "top";    // "top" = header on component face; "bottom" = flipped, posts down

/* [Quality] */
$fn = 32;

pcb_w = 12.0;   // X: long edge, carries the header
pcb_l = 10.0;   // Y: depth, sensor at the +Y end
pcb_t = 1.6;

header_n = 4;
pitch = 2.54;
header_inset = 1.27;   // header centreline from the bottom edge

// SHT31 DFN: 2.5 x 2.5 x 0.9, top end, ~2.5 mm right of centre.
dfn = 2.5;
dfn_x = pcb_w / 2 + 2.5;
dfn_y = pcb_l - 3.5;

// Silkscreen order left-to-right at the header: VIN GND SCL SDA.
pin_names = ["VIN", "GND", "SCL", "SDA"];

module pin_header(n = 4, side = "top") {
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

module sht31d_board(pins = true, pins_side = "top") {
    // PCB, with the top-left mounting hole and the two strap holes cut through.
    color("darkgreen")
        difference() {
            cube([pcb_w, pcb_l, pcb_t]);
            translate([2.3, pcb_l - 2.3, 0])
                cylinder(d = 3.0, h = pcb_t * 4, center = true);
            for (x = [pcb_w / 2 - 2.0, pcb_w / 2 + 2.0])
                translate([x, pcb_l - 1.0, 0])
                    cylinder(d = 1.0, h = pcb_t * 4, center = true);
        }

    // SHT31 DFN with its top aperture.
    color("dimgray")
        translate([dfn_x, dfn_y, pcb_t])
            difference() {
                cube([dfn, dfn, 0.9]);
                translate([dfn / 2, dfn / 2, 0.45])
                    cylinder(d = 1.0, h = 2.4, center = true);
            }

    // Pin-1 marker beside the header.
    translate([1.0, header_inset + 2.1, pcb_t])
        cylinder(d = 1.2, h = 0.2, $fn = 16);

    if (pins)
        translate([pcb_w / 2 - (header_n - 1) * pitch / 2, header_inset, pcb_t])
            pin_header(header_n, pins_side);
}

sht31d_board(pins = pins, pins_side = pins_side);
