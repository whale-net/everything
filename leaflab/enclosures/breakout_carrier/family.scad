// Render layout: carrier body with the perfboard, four soldered screw blocks,
// one sensor cable leaving port 0, blanks on the unused ports, lid lifted.
//
//   -D show_lids=false   open view
//   -D show_wires=false  no cables
use <perfboard.scad>
include <carrier_lib.scad>

show_lids = true;
show_wires = true;

module wire(pts, r = 0.55) {
    for (i = [0 : len(pts) - 2])
        hull() {
            translate(pts[i]) sphere(r = r);
            translate(pts[i + 1]) sphere(r = r);
        }
}

module terminal_block_mock(cx) {
    // KF301-style 4-way 5.08 mm screw block soldered on the board's +Y half.
    color("green")
        translate([cx - tb_len/2, block_y0, block_z])
            cube([tb_len, tb_depth, tb_height]);
    for (i = [0 : tb_poles - 1]) {
        px = block_pole_x(cx, i);
        color("silver") translate([px, block_y0 + tb_depth/2, block_z + tb_height])
            cylinder(d = 3.0, h = 0.7, $fn = 24);
        color("dimgray") translate([px, block_y0 + tb_depth/2, block_z + tb_height + 0.7])
            cube([2.4, 0.6, 0.2], center = true);
        color("dimgray") translate([px, block_y0 + tb_depth + 0.05, wire_z])
            rotate([90, 0, 0]) cylinder(d = 2.4, h = 0.5, $fn = 24);
        color("gold") translate([px, block_y0 + tb_depth/2, seat_z - 2.4])
            cube([0.7, 0.7, block_z - seat_z + 2.4]);
    }
}

color("lightsteelblue") carrier_body();

translate([0, 0, seat_z]) perfboard();

for (cx = block_xs) terminal_block_mock(cx);

// Unused ports take the friction-fit blank; port 0 stays open for a cable.
color("gainsboro")
    translate([block_xs[1], outer_y/2, wire_z]) rotate([-90, 0, 0]) port_blank();
color("gainsboro")
    translate([block_xs[2], outer_y/2, wire_z]) rotate([-90, 0, 0]) port_blank();

if (show_wires) {
    // ESP32 lead in through the -X wall, soldered to the free half of the board.
    bus_cols = ["firebrick", "dimgray", "goldenrod", "steelblue"];
    for (i = [0 : 3])
        color(bus_cols[i])
            wire([
                [-60, in_hole_y + (i - 1.5) * 1.3, wire_z],
                [-outer_x/2, in_hole_y + (i - 1.5) * 1.3, wire_z],
                [-outer_x/2 + wall + 1.2, in_hole_y + (i - 1.5) * 1.1, wire_z - 0.4],
                [-40, in_hole_y * 0.5 - 2.0, 9.2],
                [-34.0 - i * 2.54, -6.35, block_z + 1.0],
                [-34.0 - i * 2.54, -6.35, block_z + 0.2],
            ]);

    // One sensor cable out through port 0, bending into the wall opening.
    for (i = [0 : tb_poles - 1]) {
        px = block_pole_x(block_xs[0], i);
        color(bus_cols[i])
            wire([
                [px, block_y0 + tb_depth + 0.2, wire_z],
                [px, inner_y/2 - 0.5, wire_z],
                [px, outer_y/2 + 8, wire_z],
            ]);
    }
}

if (show_lids) {
    color("gainsboro") translate([0, 0, roof_z + 34]) rotate([6, 0, 0])
        carrier_lid_shape();
    color("gainsboro") translate([block_xs[3], outer_y/2 + 18, wire_z])
        rotate([-90, 0, 0]) port_blank();
}
