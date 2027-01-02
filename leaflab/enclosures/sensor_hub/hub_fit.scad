// Fit check for the sensor hub bay, lid and board at the given board size.
//
// Every piece of the top-level union must render empty.
include <hub_lib.scad>
use <../../../tools/openscad/checks.scad>

$fn = 32;

board_t = 1.6;

grown = fit_clearance + 0.05;
assert((mux_ix - 2*fit_clearance) + 2*grown > mux_ix,
       "mux lid plug is not tighter than its cavity");
assert((mux_iy - 2*fit_clearance) + 2*grown > mux_iy,
       "mux lid plug is not tighter than its cavity");
// The terminal tower and the bay openings stay on the bay over the range.
assert(mux_oy/2 >= tb_tower_half_y, "terminal tower overhangs the mux bay");
assert(tb_chase_x1 > -mux_ix/2 && tb_chase_x1 < divider_x0,
       "terminal chase does not open into the mux bay");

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
    translate([0, 0, mux_h])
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

module expected_bay_wall_band(bus) {
    difference() {
        translate([0, 0, floor_t + 0.01])
            linear_extrude(height = mux_ih - 0.02)
                rrect(mux_ix + 0.8, mux_iy + 0.8, 1.4);
        translate([0, 0, floor_t - 0.5])
            linear_extrude(height = mux_ih + 1)
                rrect(mux_ix, mux_iy, 1);
        // Wire tunnels through the divider, open at the top of the wing.
        for (cy = [hum_cy, light_cy])
            translate([divider_x0 - 1.1, cy - wire_tunnel_w/2 - 0.05, floor_t - 0.1])
                cube([wall + 2.2, wire_tunnel_w + 0.1, wing_h - floor_t + 0.2]);
        if (bus == "terminal") {
            translate([mux_x0 - 0.1, -tb_chase_half_y - 0.05, floor_t - 0.1])
                cube([wall + 0.3, 2*tb_chase_half_y + 0.1, tb_chase_h + 0.2]);
        } else {
            translate([mux_x0 - eps - 0.1, bus_y, floor_t + 7])
                rotate([0, 90, 0])
                    cylinder(d = bus_d + 0.1, h = wall + 2*eps + 0.3);
        }
    }
}

module tunnel_gauge(y) {
    // Full height of the taller wing wall: the slot has to stay open-topped.
    translate([divider_x0 - 0.5, y - wire_tunnel_w/2 + 0.05, floor_t + 0.05])
        cube([wall + 1, wire_tunnel_w - 0.1, wing_h - floor_t - 0.1]);
}

module chase_gauge() {
    translate([tb_inner_x0 + 1.25, -tb_chase_half_y + 0.1, floor_t + 0.05])
        cube([tb_chase_x1 - (tb_inner_x0 + 1.25) - 0.05,
              2*tb_chase_half_y - 0.2, tb_chase_h - 0.1]);
}

module expected_lid_plug() {
    translate([0, 0, mux_h - plug_h])
        linear_extrude(height = plug_h)
            rrect(mux_ix - 2*fit_clearance, mux_iy - 2*fit_clearance, 1);
}

module bay_checks(bus) {
    no_merge() { hub_body(bus); header_joints(); }
    intersection() { hub_body(bus); board_gauge(); }
    intersection() { hub_body(bus); lid_seated_plug(); }
    intersection() { hub_body(bus); pilot_pins(); }
    intersection() { hub_body(bus); expected_void(); }
    difference() { expected_bay_wall_band(bus); hub_body(bus); }
    intersection() { hub_body(bus); tunnel_gauge(hum_cy); }
    intersection() { hub_body(bus); tunnel_gauge(light_cy); }
    if (bus == "terminal")
        intersection() { hub_body(bus); chase_gauge(); }
}

union() {
    bay_checks("hole");
    bay_checks("terminal");
    difference() {
        expected_lid_plug();
        translate([0, 0, mux_h]) breakout_lid(mux_ix, mux_iy, vents = false);
    }
}
