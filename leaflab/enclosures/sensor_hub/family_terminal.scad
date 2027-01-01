// Render layout for the terminal-block variant: hub body with the 4-way bus
// terminal, boards seated, wire runs, and the two lids lifted.
//
//   -D show_lids=false   open view for the wiring screenshot
//   -D show_wires=false  plain assembly view
use <../sensors/tca9548a.scad>
use <../sensors/sht31d.scad>
use <../sensors/bh1750.scad>
include <hub_lib.scad>

show_lids = true;
show_wires = true;

// Mux board origin and header row geometry (matches sensors/tca9548a.scad).
mux_z = floor_t + mux_boss_h;
mux_pin_y = -mux_board_w/2 + 1.27;              // main-bus row, -Y side
mux_pin_x = function(i) -mux_board_l/2 + 1.78 + i * 2.54;
mux_pin_z = mux_z + 1.6 + 7.8;

// Sensor header rows (both boards turned -90 deg, header row on the -X side).
sht_pin_y = function(k) hum_cy + (k - 1.5) * 2.54;
bh_pin_y = function(k) light_cy + (k - 1.5) * 2.54;
pod_pin_x = pod_x0 + 4.0;
pod_pin_z = floor_t + 1.6 + 8.0;

// Seated terminal block: body against the tower back wall, pins in the chase.
tb_body_x0 = tb_inner_x0 + tb_clr;
tb_pin_x = tb_body_x0 + tb_depth/2;
tb_pole_y = function(i) (i - (tb_poles - 1)/2) * tb_pitch;

module wire(pts, r = 0.55) {
    for (i = [0 : len(pts) - 2])
        hull() {
            translate(pts[i]) sphere(r = r);
            translate(pts[i + 1]) sphere(r = r);
        }
}

module terminal_block() {
    // KF301-style 4-way 5.08 mm screw block, seated in the tower pocket.
    translate([tb_body_x0, -tb_len/2, tb_seat]) {
        color("green")
            cube([tb_depth, tb_len, tb_height]);
        for (i = [0 : tb_poles - 1]) {
            py = tb_len/2 + tb_pole_y(i);
            // Screw heads on top.
            color("silver") translate([tb_depth/2, py, tb_height])
                cylinder(d = 3.0, h = 0.7, $fn = 24);
            color("dimgray") translate([tb_depth/2, py, tb_height + 0.7])
                cube([0.6, 2.4, 0.2], center = true);
            // Wire entry wells on the front face.
            color("dimgray") translate([-0.6, py, tb_wire_z])
                rotate([0, 90, 0]) cylinder(d = 2.4, h = 0.8, $fn = 24);
            // Solder pins into the chase.
            color("gold") translate([tb_depth/2, py, -4.0])
                cube([0.7, 0.7, 4.0], center = true);
        }
    }
}

color("lightsteelblue") hub_body(bus = "terminal");
terminal_block();

translate([-mux_board_l/2, -mux_board_w/2, mux_z])
    tca9548a_board(pins = true);
translate([sht_ox, sht_oy, floor_t]) rotate([0, 0, -90])
    sht31d_board(pins = true);
translate([bh_ox, bh_oy, floor_t]) rotate([0, 0, -90])
    bh1750_board(pins = true);

if (show_wires) {
    // Bus entering the terminal block from outside.
    bus_cols = ["firebrick", "dimgray", "goldenrod", "steelblue"];
    for (i = [0 : 3]) {
        color(bus_cols[i])
            wire([
                [-46, tb_pole_y(i), tb_seat + tb_wire_z],
                [tb_x0 + 1.0, tb_pole_y(i), tb_seat + tb_wire_z],
                [tb_body_x0 + 0.5, tb_pole_y(i), tb_seat + tb_wire_z],
            ], r = 0.7);
        // Jumper from the block pin, through the chase, to the mux bus row.
        color(bus_cols[i])
            wire([
                [tb_pin_x, tb_pole_y(i), tb_seat - 3.6],
                [tb_pin_x + 0.5, tb_pole_y(i) * 0.8, floor_t + 1.4],
                [-20.5, tb_pole_y(i) * 0.6 - 1.2, floor_t + 1.4],
                [tb_chase_x1, tb_pole_y(i) * 0.4 - 3.2, floor_t + 2.2],
                [-16.2, -7.6 + i * 0.4, mux_pin_z - 2.6],
                [mux_pin_x(i) - 0.9, -8.6, mux_pin_z - 1.0],
                [mux_pin_x(i), mux_pin_y, mux_pin_z],
            ]);
    }

    // Channel leads to the sensor pods.
    chan_cols = ["seagreen", "teal"];
    for (k = [0 : 1])
        color(chan_cols[k])
            wire([
                [mux_pin_x(8 + k), mux_pin_y, mux_pin_z],
                [mux_pin_x(8 + k) + 0.6, -8.6, mux_pin_z - 2.0],
                [15.6, -8.6 - k * 0.9, 8.0],
                [17.6, -9.2 - k * 0.9, 4.6],
                [19.2, -9.2 - k * 0.9, 3.3],
                [21.8, -9.2 - k * 0.9, 3.3],
                [23.4, -10.4 + k * 2.5, 6.6],
                [pod_pin_x, sht_pin_y(1 + k), pod_pin_z],
            ]);
    for (k = [0 : 1])
        color(chan_cols[k])
            wire([
                [mux_pin_x(10 + k), mux_pin_y, mux_pin_z],
                [mux_pin_x(10 + k) + 0.4, -8.4, mux_pin_z - 2.4],
                [15.9, -6.4 + k * 0.8, 7.2],
                [17.0, -1.5 + k * 0.6, 5.4],
                [17.0, 4.0 + k * 0.6, 4.2],
                [18.6, 8.8 + k * 0.9, 3.3],
                [21.8, 8.8 + k * 0.9, 3.3],
                [23.4, 8.4 + k * 2.5, 6.6],
                [pod_pin_x, bh_pin_y(1 + k), pod_pin_z],
            ]);
}

if (show_lids) {
    color("gainsboro") translate([0, 0, mux_h + 44]) rotate([-6, 0, 0])
        breakout_lid(mux_ix, mux_iy, vents = false);
    color("gainsboro") translate([pod_cx, hum_cy - 6, wing_h + 36]) rotate([6, 0, 0])
        hum_lid();
}
