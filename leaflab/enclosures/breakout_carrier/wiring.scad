// Bottom (solder-side) wiring layout for the breakout perfboard.
//
// The perfboard holes are independent, so the four blocks are daisy-chained
// into four bus rails on the underside: one rail per signal on the four free
// middle hole rows (V +3.81, GND +1.27, SDA -1.27, SCL -3.81). Each block pin
// drops a short jumper down its own column to its rail, and the ESP32 lead
// solders into the four rail holes at the left end (x = -31.75).
use <perfboard.scad>
include <carrier_lib.scad>

$fn = 48;
show_board = true;
show_wires = true;

// Local frame: board flipped so the solder side faces +Z.
flip_z = board_t;

module wire(pts, r = 0.55) {
    for (i = [0 : len(pts) - 2])
        hull() {
            translate(pts[i]) sphere(r = r);
            translate(pts[i + 1]) sphere(r = r);
        }
}

module block_pins() {
    // Pins poking through the perfboard holes, seen from the solder side.
    for (sy = block_sides, cx = block_cxs, i = [0 : tb_poles - 1]) {
        px = block_pole_x(cx, i);
        py = sy * block_pin_y;
        color("silver") translate([px, py, flip_z + 0.05])
            cylinder(d = 2.0, h = 0.3, $fn = 20);
        color("gold") translate([px, py, flip_z + 0.3])
            cube([0.7, 0.7, 1.4], center = true);
    }
}

module bottom_wiring() {
    bus_cols = ["firebrick", "dimgray", "goldenrod", "steelblue"];
    bus_x0 = -31.75;
    bus_x1 = max([for (cx = block_cxs, i = [0 : tb_poles - 1])
                     block_pole_x(cx, i)]);
    z_rail = flip_z + 0.4;
    z_tap = flip_z + 1.1;

    // Taps: each block pin down its own column to its signal's bus row.
    for (sy = block_sides, cx = block_cxs, i = [0 : tb_poles - 1]) {
        px = block_pole_x(cx, i);
        color(bus_cols[i])
            wire([
                [px, sy * block_pin_y, z_tap],
                [px, bus_y(i), z_tap],
            ], r = 0.45);
    }

    // Bus rails: one wire per signal along its middle hole row.
    for (i = [0 : 3])
        color(bus_cols[i])
            wire([
                [bus_x0, bus_y(i), z_rail],
                [bus_x1, bus_y(i), z_rail],
            ], r = 0.5);

    // ESP32 lead soldered into the four rail holes at the left end.
    for (i = [0 : 3])
        color(bus_cols[i])
            wire([
                [-48, bus_y(i) * 0.4, flip_z + 3.0],
                [-38, bus_y(i) * 0.8, flip_z + 2.4],
                [bus_x0, bus_y(i), z_rail],
            ], r = 0.55);
}

if (show_board)
    translate([0, 0, flip_z]) rotate([180, 0, 0]) perfboard();

block_pins();
if (show_wires) bottom_wiring();
