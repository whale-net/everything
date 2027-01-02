// Fit check for the mux box and lid at the given board dimensions.
//
// Every piece of the top-level union must render empty.
include <mux_dims.scad>
use <../../../tools/openscad/checks.scad>

$fn = 32;

board_t = 1.6;
top = floor_t + mux_ih;

// A plug grown past the designed clearance must be wider than the cavity, so
// the body wall checks below cannot pass with an oversized cavity.
grown = fit_clearance + 0.05;
assert((mux_ix - 2*fit_clearance) + 2*grown > mux_ix,
       "mux lid plug is not tighter than its cavity");
assert((mux_iy - 2*fit_clearance) + 2*grown > mux_iy,
       "mux lid plug is not tighter than its cavity");

module board_gauge() {
    translate([-mux_board_l/2, -mux_board_w/2, floor_t + mux_boss_h + 0.05])
        cube([mux_board_l, mux_board_w, board_t]);
}

module header_joints() {
    // Solder joints under the two HW-617 header rows, 1.27 mm in from the long
    // edges. That board has its M3 holes 4.5 mm in; smaller insets, and boards
    // too short for a 12-pin row, have unknown header positions.
    if (mux_hole_inset >= 4.5 && mux_board_l >= 12 * 2.54)
        for (i = [-5.5 : 5.5], s = [-1, 1])
            translate([i * 2.54, s * (mux_board_w/2 - 1.27),
                       floor_t + mux_boss_h - 1.5])
                cylinder(d = 2, h = 1.49);
}

module pilot_pins() {
    for (sx = [-1, 1], sy = [-1, 1])
        translate([sx * (mux_board_l/2 - mux_hole_inset),
                   sy * (mux_board_w/2 - mux_hole_inset), floor_t - 0.5])
            cylinder(d = mux_pilot_d - 0.2, h = mux_boss_h + 1);
}

module lid_seated_plug() {
    translate([0, 0, top])
        intersection() {
            breakout_lid(mux_ix, mux_iy, vents = false);
            translate([-100, -100, -plug_h - 1])
                cube([200, 200, plug_h + 1 - 0.01]);
        }
}

module expected_void() {
    difference() {
        translate([0, 0, floor_t + 0.02])
            linear_extrude(height = mux_ih - 0.04)
                rrect(mux_ix - 0.04, mux_iy - 0.04, 0.98);
        for (sx = [-1, 1], sy = [-1, 1])
            translate([sx * (mux_board_l/2 - mux_hole_inset),
                       sy * (mux_board_w/2 - mux_hole_inset), floor_t - 1])
                cylinder(d = mux_boss_d + 0.02, h = mux_boss_h + 2);
    }
}

module expected_wall_band() {
    difference() {
        translate([0, 0, floor_t + 0.01])
            linear_extrude(height = mux_ih - 0.02)
                rrect(mux_ix + 0.8, mux_iy + 0.8, 1.4);
        translate([0, 0, floor_t - 0.5])
            linear_extrude(height = mux_ih + 1)
                rrect(mux_ix, mux_iy, 1);
        // Port holes open through the walls.
        translate([-mux_ix/2 - wall - eps - 0.1, 0, floor_t + 7])
            rotate([0, 90, 0])
                cylinder(d = 6.1, h = wall + 2*eps + 0.3);
        for (y = [-9.3, -3.1, 3.1, 9.3])
            translate([mux_ix/2 - eps - 0.1, y, floor_t + 7])
                rotate([0, 90, 0])
                    cylinder(d = 4.3, h = wall + 2*eps + 0.3);
    }
}

module expected_bosses() {
    for (sx = [-1, 1], sy = [-1, 1])
        translate([sx * (mux_board_l/2 - mux_hole_inset),
                   sy * (mux_board_w/2 - mux_hole_inset), floor_t])
            difference() {
                intersection() {
                    cylinder(d = mux_boss_d - 0.1, h = mux_boss_h - 0.05);
                    translate([-mux_boss_d, sy > 0 ? -mux_boss_d : 0.05 - mux_boss_flat, 0])
                        cube([2*mux_boss_d, mux_boss_d + mux_boss_flat - 0.05, mux_boss_h]);
                }
                translate([0, 0, -1])
                    cylinder(d = mux_pilot_d + 0.1, h = mux_boss_h + 2);
            }
}

module expected_lid_plug() {
    translate([0, 0, top - plug_h])
        linear_extrude(height = plug_h)
            rrect(mux_ix - 2*fit_clearance, mux_iy - 2*fit_clearance, 1);
}

union() {
    no_merge() { mux_box(); header_joints(); }
    // Lid plug, board and pilot pins stay clear of the body.
    intersection() { mux_box(); lid_seated_plug(); }
    intersection() { mux_box(); board_gauge(); }
    intersection() { mux_box(); pilot_pins(); }
    // The cavity is neither too small nor too large, and the bosses are solid
    // where the board sits.
    intersection() { mux_box(); expected_void(); }
    difference() { expected_wall_band(); mux_box(); }
    difference() { expected_bosses(); mux_box(); }
    // The lid plug is no smaller than the designed clearance allows.
    difference() {
        expected_lid_plug();
        translate([0, 0, top]) breakout_lid(mux_ix, mux_iy, vents = false);
    }
}
