// Fit check for the carrier, perfboard and lid at the given board size.
//
// Every piece of the top-level union must render empty.
include <carrier_lib.scad>
use <../../../tools/openscad/checks.scad>

$fn = 32;

guide_h = seat_z + board_t + 1.4;

grown = fit_clearance + 0.05;
assert((inner_x - 2*fit_clearance) + 2*grown > inner_x,
       "carrier lid plug is not tighter than its cavity");
assert((inner_y - 2*fit_clearance) + 2*grown > inner_y,
       "carrier lid plug is not tighter than its cavity");
assert(post_x - post/2 > 0 && post_x + post/2 <= board_l/2,
       "carrier post falls outside the board length");
assert(post_y - post/2 > 0 && post_y + post/2 <= board_w/2,
       "carrier post falls outside the board width");
assert(total_cols % 2 == 0, "perfboard column count must be even");

module lid_seated_plug() {
    translate([0, 0, roof_z])
        intersection() {
            carrier_lid_shape();
            translate([-200, -200, -plug_h - 1])
                cube([400, 400, plug_h + 1 - 0.01]);
        }
}

module block_pin_gauges() {
    for (sy = block_sides, cx = block_cxs, i = [0 : tb_poles - 1])
        translate([block_pole_x(cx, i), sy * block_pin_y, seat_z + 0.05])
            cylinder(d = hole_d - 0.1, h = board_t - 0.1);
}

module solder_joints() {
    // A joint under every drilled hole: block pins, bus rails or the lead.
    for (x = hole_xs, y = hole_ys)
        translate([x, y, seat_z - 2])
            cylinder(d = 2, h = 1.95);
}

module expected_void() {
    difference() {
        translate([0, 0, floor_t + 0.02])
            linear_extrude(height = inner_h - 0.04)
                rrect(inner_x - 0.04, inner_y - 0.04, 0.98);
        // Support posts.
        for (sx = [-1, 1], sy = [-1, 1])
            translate([sx * post_x - post/2 - 0.02,
                       sy * post_y - post/2 - 0.02, floor_t - 1])
                cube([post + 0.04, post + 0.04, seat_z + 1]);
        // Corner guides.
        for (sx = [-1, 1], sy = [-1, 1]) {
            x0 = sx > 0 ? board_l/2 + corner_clr
                        : -(board_l/2 + corner_clr + post);
            y0 = sy > 0 ? board_w/2 + corner_clr
                        : -(board_w/2 + corner_clr + post);
            translate([x0 - 0.02, y0 - 0.02, floor_t - 1])
                cube([post + 0.04, post + 0.04, guide_h + 1]);
        }
    }
}

module expected_wall_band() {
    difference() {
        translate([0, 0, floor_t + 0.01])
            linear_extrude(height = inner_h - 0.02)
                rrect(inner_x + 0.8, inner_y + 0.8, 1.4);
        translate([0, 0, floor_t - 0.5])
            linear_extrude(height = inner_h + 1)
                rrect(inner_x, inner_y, 1);
        // Cable ports through both long walls.
        for (sy = block_sides, cx = block_cxs)
            translate([cx - port_w/2 - 0.05,
                       sy > 0 ? inner_y/2 - 1.1 : -inner_y/2 - wall - 1.1,
                       wire_z - port_h/2 - 0.05])
                cube([port_w + 0.1, wall + 2.2, port_h + 0.1]);
        // ESP32 lead entry through the -X wall.
        translate([-outer_x/2 - eps - 0.2, in_hole_y, wire_z])
            rotate([0, 90, 0])
                cylinder(d = in_hole_d + 0.1, h = wall + 2*eps + 0.4);
    }
}

module expected_lid_plug() {
    translate([0, 0, roof_z - plug_h])
        linear_extrude(height = plug_h)
            rrect(inner_x - 2*fit_clearance, inner_y - 2*fit_clearance, 1);
}

union() {
    no_merge() { carrier_body(); solder_joints(); }
    // Lid plug clears the body walls; the board sits clear of body material;
    // every block pin lands on a perfboard hole.
    intersection() { carrier_body(); lid_seated_plug(); }
    intersection() {
        carrier_body();
        translate([0, 0, seat_z + 0.02]) perfboard();
    }
    intersection() {
        translate([0, 0, seat_z]) perfboard();
        block_pin_gauges();
    }
    // The cavity is neither too small nor too large.
    intersection() { carrier_body(); expected_void(); }
    difference() { expected_wall_band(); carrier_body(); }
    // The lid plug is no smaller than the designed clearance allows.
    difference() {
        expected_lid_plug();
        translate([0, 0, roof_z]) carrier_lid_shape();
    }
}
