// TCA9548A I2C multiplexer breakout — AITRIP / HW-617 2x12 board.
//
// Amazon B0B2VSP488 ships this compact 2x12 board, not the 1+8 four-pin-header
// version. PCB 31.5 x 21.4 x 1.6 mm, one 12-pin row on each long edge, two M3
// holes inset 4.5 mm on diagonal corners (inside the pin rows, clear of the
// 2.54 mm insulator), address straps A0/A1/A2 on the header — there are no
// solder jumpers. Pin order below is the silkscreen order, left to right.
//
// Placement: no air-sensitive element, so it only needs clearance for the two
// pin rows and short channel jumpers. Put it in the body of the enclosure
// beside the ESP32, away from vents.

/* [Header] */
pins = true;          // false = bare board
pins_side = "top";    // "top" = header on component face; "bottom" = flipped, posts down

/* [Quality] */
$fn = 32;

pcb_w = 31.5;   // X, the long edge that carries a 12-pin row
pcb_l = 21.4;   // Y
pcb_t = 1.6;

row_n = 12;
pitch = 2.54;
row_inset = 1.27;
row_span = (row_n - 1) * pitch;   // 27.94 mm
row_start = (pcb_w - row_span) / 2;

// Silkscreen order for the two rows, read left-to-right with the component
// side up and the main-bus end on the left.
bus_row = ["VIN", "GND", "SDA", "SCL", "RST", "A0", "A1", "A2",
           "SD0", "SC0", "SD1", "SC1"];
chan_row = ["SC7", "SD7", "SC6", "SD6", "SC5", "SD5", "SC4", "SD4",
            "SC3", "SD3", "SC2", "SD2"];

module pin_header(n = 12, side = "top") {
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

module tca9548a_board(pins = true, pins_side = "top") {
    color("darkblue")
        difference() {
            cube([pcb_w, pcb_l, pcb_t]);
            // M3 clearance holes, diagonal corners, inside both pin rows.
            for (p = [[4.5, 4.5], [pcb_w - 4.5, pcb_l - 4.5]])
                translate([p[0], p[1], 0])
                    cylinder(d = 3.2, h = pcb_t * 4, center = true);
        }

    // TCA9548A TSSOP-24, centred.
    color("dimgray")
        translate([pcb_w / 2 - 3.9, pcb_l / 2 - 2.2, pcb_t])
            cube([7.8, 4.4, 1.1]);

    // Pin-1 marker at the main-bus (VIN) end of the lower row.
    translate([2.4, 3.4, pcb_t])
        cylinder(d = 1.2, h = 0.2, $fn = 16);

    if (pins) {
        translate([row_start, row_inset, pcb_t])
            pin_header(row_n, pins_side);
        translate([row_start, pcb_l - row_inset, pcb_t])
            pin_header(row_n, pins_side);
    }
}

tca9548a_board(pins = pins, pins_side = pins_side);
