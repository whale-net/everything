// Render layout: hub body with boards seated, wire runs, and the lids lifted.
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
mux_pin_y = -mux_board_l/2 + 1.27;              // main-bus row, -Y side
mux_pin_x = function(i) -mux_board_w/2 + 1.78 + i * 2.54;
mux_pin_z = mux_z + 1.6 + 7.8;

// Sensor header rows (both boards turned -90 deg, header row on the -X side).
sht_pin_y = function(k) hum_cy + (k - 1.5) * 2.54;
bh_pin_y = function(k) light_cy + (k - 1.5) * 2.54;
pod_pin_x = pod_x0 + 4.0;
pod_pin_z = floor_t + 1.6 + 8.0;

module wire(pts, r = 0.55) {
    for (i = [0 : len(pts) - 2])
        hull() {
            translate(pts[i]) sphere(r = r);
            translate(pts[i + 1]) sphere(r = r);
        }
}

color("lightsteelblue") hub_body();

translate([-mux_board_w/2, -mux_board_l/2, mux_z])
    tca9548a_board(pins = true);
translate([sht_ox, sht_oy, floor_t]) rotate([0, 0, -90])
    sht31d_board(pins = true);
translate([bh_ox, bh_oy, floor_t]) rotate([0, 0, -90])
    bh1750_board(pins = true);

if (show_wires) {
    // Main bus: VIN GND SDA SCL in through the -X wall.
    bus_cols = ["firebrick", "dimgray", "goldenrod", "steelblue"];
    for (i = [0 : 3])
        color(bus_cols[i])
            wire([
                [-30, bus_y + (i - 1.5) * 1.3, floor_t + 7],
                [mux_x0, bus_y + (i - 1.5) * 1.3, floor_t + 7],
                [mux_x0 + wall + 1.4, bus_y + (i - 1.5) * 1.3, floor_t + 7],
                [mux_pin_x(i) - 2.6, bus_y + (i - 1.5) * 0.5, floor_t + 7.8],
                [mux_pin_x(i) - 0.4, mux_pin_y + 0.4, floor_t + 8.0],
                [mux_pin_x(i), mux_pin_y, floor_t + 8.0],
            ]);

    // Channel leads: channels 0 and 1 are pins 8..11 of the main-bus row.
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
    color("gainsboro") translate([pod_cx, light_cy + 6, wing_h + 36]) rotate([-6, 0, 0])
        light_lid();
}
