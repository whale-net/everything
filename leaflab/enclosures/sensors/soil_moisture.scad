// Capacitive soil moisture sensor — AITRIP / HW-390 v2.0 single-blade probe.
//
// Amazon B094J8XD83 is a 10-pack of this board. 98 x 23 x 1.6 mm: the top
// ~30 mm is the electronics, then a plain 23 mm blade, then a ~10.5 mm tapered
// tip. There is no fork — the two-prong board is a different product.
//
// Placement: the white silkscreen line ~31 mm from the top edge is the maximum
// soil/water line. Anything above it (555 timer and connector) must stay dry,
// so the blade either exits the enclosure floor through a gasket or the
// electronics sit in a sealed pot-top housing above the soil line.

/* [Header] */
pins = true;          // false = bare board
pins_side = "top";    // "top" = header on component face; "bottom" = flipped, posts down

/* [Quality] */
$fn = 32;

pcb_w = 23.0;    // X
pcb_l = 98.0;    // Y, connector at y = 0, tip at y = 98
pcb_t = 1.6;

blade_start = 30.0;     // electronics end here
taper_start = 87.5;     // blade ends, taper begins
tip_l = 10.5;
tip_w = 4.0;            // rounded point width

keep_dry = 31.0;        // silkscreen max soil line, measured from y = 0

header_n = 3;
pitch = 2.54;
header_inset = 1.27;

// Silkscreen order left-to-right: GND VCC AOUT.
pin_names = ["GND", "VCC", "AOUT"];

// The blade outline in the XY plane: rectangle hulled into the rounded tip.
module blade_outline() {
    hull() {
        square([pcb_w, taper_start]);
        translate([pcb_w / 2, taper_start + tip_l - tip_w / 2])
            circle(d = tip_w);
    }
}

module pin_header(n = 3, side = "top") {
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

module soil_moisture_board(pins = true, pins_side = "top") {
    // Blade with the keep-dry line scored across its face.
    color("darkgreen")
        difference() {
            linear_extrude(pcb_t) blade_outline();
            translate([-1, keep_dry - 0.4, pcb_t - 0.4])
                cube([pcb_w + 2, 0.8, 1.0]);
        }

    // 555 timer and support passives on the electronics end.
    color("dimgray")
        translate([pcb_w / 2 - 2.0, 14.0, pcb_t])
            cube([4.0, 5.0, 1.6]);

    // Pin-1 marker beside the header.
    translate([pcb_w / 2 - 4.3, header_inset + 2.4, pcb_t])
        cylinder(d = 1.2, h = 0.2, $fn = 16);

    if (pins)
        translate([pcb_w / 2 - (header_n - 1) * pitch / 2, header_inset, pcb_t])
            pin_header(header_n, pins_side);
}

soil_moisture_board(pins = pins, pins_side = pins_side);
