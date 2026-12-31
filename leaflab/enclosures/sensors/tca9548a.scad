// TCA9548A I2C multiplexer breakout — AITRIP / HW-617 2x12 board.
//
// Amazon B0B2VSP488 ships this compact 2x12 board, not the 1+8 four-pin-header
// version. PCB 31.5 x 21.4 x 1.6 mm, one 12-pin row on each long edge, two M3
// holes on diagonal corners, address straps A0/A1/A2 on the header (there are
// no solder jumpers). Pin order is the silkscreen order, left to right.
//
// Placement: this board carries no air-sensitive element, so it only needs
// room for the two long pin rows and short bus jumpers. Put it in the
// enclosure body beside the ESP32, not near a vent.

/* [Variant] */
pins = true;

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

// Silkscreen order for the two rows, as read left-to-right with the component
// side up and the main-bus end on the left.
bus_row = ["VIN", "GND", "SDA", "SCL", "RST", "A0", "A1", "A2",
           "SD0", "SC0", "SD1", "SC1"];
chan_row = ["SC7", "SD7", "SC6", "SD6", "SC5", "SD5", "SC4", "SD4",
            "SC3", "SD3", "SC2", "SD2"];

module pin_header(n = 12) {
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

module tca9548a_board(pins = true) {
    color("darkblue")
        cube([pcb_w, pcb_l, pcb_t]);

    // TCA9548A TSSOP-24, centred.
    color("dimgray")
        translate([pcb_w / 2 - 3.9, pcb_l / 2 - 2.2, pcb_t])
            cube([7.8, 4.4, 1.1]);

    // M3 mounting holes on diagonal corners.
    for (p = [[3.0, 3.0], [pcb_w - 3.0, pcb_l - 3.0]])
        translate([p[0], p[1], 0])
            cylinder(d = 3.2, h = pcb_t * 4, center = true);

    // Pin-1 marker at the main-bus (VIN) end of the lower row.
    translate([row_start - 2.0, row_inset + 2.2, pcb_t])
        cylinder(d = 1.2, h = 0.2, $fn = 16);

    if (pins) {
        translate([row_start, row_inset, pcb_t])
            pin_header(row_n);
        translate([row_start, pcb_l - row_inset, pcb_t])
            pin_header(row_n);
    }
}

tca9548a_board(pins = pins);
