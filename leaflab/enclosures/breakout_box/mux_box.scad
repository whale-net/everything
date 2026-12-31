// Side enclosure for the TCA9548A I2C mux (HW-617, 31.5 x 21.4 x 1.6 mm).
// Main bus enters at -X, four channel cables leave at +X.
include <box_lib.scad>

mux_ix = 36;
mux_iy = 26;
mux_ih = 16;

board_w = 31.5;
board_l = 21.4;
hole_inset = 4.5;
boss_h = 3.0;
boss_d = 6.5;
pilot_d = 2.8;

module mux_box() {
    difference() {
        union() {
            breakout_box(mux_ix, mux_iy, mux_ih);
            for (sx = [-1, 1], sy = [-1, 1])
                translate([sx * (board_w/2 - hole_inset),
                           sy * (board_l/2 - hole_inset), floor_t])
                    cylinder(d = boss_d, h = boss_h);
        }
        // M3 pilot holes in the board bosses.
        for (sx = [-1, 1], sy = [-1, 1])
            translate([sx * (board_w/2 - hole_inset),
                       sy * (board_l/2 - hole_inset), floor_t - 1])
                cylinder(d = pilot_d, h = boss_h + 2);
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

color("lightsteelblue")
    mux_box();
