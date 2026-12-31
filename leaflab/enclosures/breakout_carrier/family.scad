// Render layout: carrier body with the perfboard, four soldered screw blocks
// (two per long edge), one sensor cable out, blanks on the unused ports, and
// the lid lifted.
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

module terminal_block_mock(cx, sy) {
    // KF301-style 4-way 5.08 mm screw block soldered on one hole row.
    y0 = block_body_y0(sy);
    wy = block_wire_y(sy);
    color("green")
        translate([cx - tb_len/2, y0, block_z])
            cube([tb_len, tb_depth, tb_height]);
    for (i = [0 : tb_poles - 1]) {
        px = block_pole_x(cx, i);
        color("silver") translate([px, sy * block_pin_y, block_z + tb_height])
            cylinder(d = 3.0, h = 0.7, $fn = 24);
        color("dimgray") translate([px, sy * block_pin_y, block_z + tb_height + 0.7])
            cube([2.4, 0.6, 0.2], center = true);
        color("dimgray") translate([px, wy + sy * 0.05, wire_z])
            rotate([90, 0, 0]) cylinder(d = 2.4, h = 0.5, $fn = 24);
        color("gold") translate([px, sy * block_pin_y, seat_z - 2.4])
            cube([0.7, 0.7, block_z - seat_z + 2.4]);
    }
}

color("lightsteelblue") carrier_body();

translate([0, 0, seat_z]) perfboard();

for (sy = block_sides, cx = block_cxs) terminal_block_mock(cx, sy);

// Blanks on the three unused ports; the +Y / +X port carries a cable.
for (sy = block_sides, cx = block_cxs)
    if (!(sy > 0 && cx > 0))
        color("gainsboro")
            translate([cx, sy * outer_y/2, wire_z])
                rotate([sy > 0 ? -90 : 90, 0, 0]) port_blank();

if (show_wires) {
    bus_cols = ["firebrick", "dimgray", "goldenrod", "steelblue"];

    // ESP32 lead in through the -X wall, soldered to the bus holes on top.
    for (i = [0 : 3])
        color(bus_cols[i])
            wire([
                [-60, (i - 1.5) * 1.3, wire_z],
                [-outer_x/2, (i - 1.5) * 1.3, wire_z],
                [-outer_x/2 + wall + 1.2, (i - 1.5) * 1.1, wire_z - 0.4],
                [-40, (i - 1.5) * 1.6, 9.6],
                [-33.0, bus_y(i), block_z + 1.0],
                [-31.75, bus_y(i), block_z + 0.3],
            ]);

    // One sensor cable out of the +Y / +X port, fanning from its block.
    for (i = [0 : tb_poles - 1]) {
        px = block_pole_x(block_cxs[1], i);
        color(bus_cols[i])
            wire([
                [px, block_wire_y(1) + 0.2, wire_z],
                [px, inner_y/2 - 0.5, wire_z],
                [px, outer_y/2 + 8, wire_z],
            ]);
    }
}

if (show_lids) {
    color("gainsboro") translate([0, 0, roof_z + 34]) rotate([6, 0, 0])
        carrier_lid_shape();
    color("gainsboro") translate([block_cxs[0], -outer_y/2 - 16, wire_z])
        rotate([90, 0, 0]) port_blank();
}
