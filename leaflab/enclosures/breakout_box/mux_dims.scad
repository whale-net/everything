// Shared dimensions and geometry for the TCA9548A mux bay and its lid.
//
// Length runs along the board's long edge; width along its short edge.
include <box_lib.scad>

/* [Mux board] */
mux_board_l = 31.5;      // [24:0.1:40]
mux_board_w = 21.4;      // [20.5:0.1:30]
mux_hole_inset = 4.5;    // [3:0.5:6]

/* [Mux cavity] */
mux_ih = 16;
mux_clearance_l = 4.5;
mux_clearance_w = 4.6;
mux_ix = mux_board_l + mux_clearance_l;
mux_iy = mux_board_w + mux_clearance_w;

/* [Mux board bosses] */
mux_boss_h = 3.0;
mux_boss_d = 6.5;
mux_pilot_d = 2.8;

module mux_box() {
    difference() {
        union() {
            breakout_box(mux_ix, mux_iy, mux_ih);
            for (sx = [-1, 1], sy = [-1, 1])
                translate([sx * (mux_board_l/2 - mux_hole_inset),
                           sy * (mux_board_w/2 - mux_hole_inset), floor_t])
                    cylinder(d = mux_boss_d, h = mux_boss_h);
        }
        // M3 pilot holes in the board bosses.
        for (sx = [-1, 1], sy = [-1, 1])
            translate([sx * (mux_board_l/2 - mux_hole_inset),
                       sy * (mux_board_w/2 - mux_hole_inset), floor_t - 1])
                cylinder(d = mux_pilot_d, h = mux_boss_h + 2);
        // Main bus (I2C + power) out the -X wall.
        translate([-mux_ix/2 - wall - eps, 0, floor_t + 7])
            rotate([0, 90, 0])
                cylinder(d = 6, h = wall + 2*eps);
        // Four channel cables out the +X wall.
        for (y = [-9.3, -3.1, 3.1, 9.3])
            translate([mux_ix/2 - eps, y, floor_t + 7])
                rotate([0, 90, 0])
                    cylinder(d = 4.2, h = wall + 2*eps);
    }
}
