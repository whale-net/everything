// Dimensions and geometry for the fused LeafLab sensor hub.
//
// One print holds the TCA9548A mux bay with two sensor pods fused onto its +X
// side. The main bus enters the mux bay through the -X wall; two wire tunnels
// through the divider carry the channel leads on to the SHT31-D and BH1750
// pods, so no jumper is visible outside the enclosure.
include <../breakout_box/box_lib.scad>

/* [Quality] */
$fn = 64;

/* [Mux bay] */
mux_ix = 36;
mux_iy = 26;
mux_ih = 16;

mux_board_w = 31.5;     // TCA9548A (HW-617) PCB
mux_board_l = 21.4;
mux_hole_inset = 4.5;
mux_boss_h = 3.0;
mux_boss_d = 6.5;
mux_pilot_d = 2.8;

/* [Sensor pods] */
pod_ix = 22;            // fits the SHT31-D and BH1750 with header clearance
pod_iy = 16;
pod_ih = 12;            // header posts end 0.4 mm below the lid plug
pod_gap = wall;         // divider between the two pods
pod_plug_h = 1.5;       // shallow lid plug so the posts clear it

/* [Wiring] */
wire_tunnel_w = 6;
wire_tunnel_h = 6;
wire_tunnel_r = 2;
bus_d = 6;
bus_y = -8.5;           // lines up with the mux main-bus pin row

/* [Bus terminal block] */
tb_pitch = 5.08;        // KF301-style 4-way screw block
tb_poles = 4;
tb_len = 20.6;
tb_depth = 10.0;
tb_height = 10.2;
tb_clr = 0.3;
tb_chase_h = 4.0;       // wire chase under the block, clears its pins
tb_wire_z = 4.5;        // wire entry height above the block seat
tb_wire_d = 3.4;

/* [Lid openings] */
vent_len = 12;
vent_w = 2.2;
vent_pitch = 3.4;
vent_slots = 3;

/* [Derived layout] */
mux_ox = mux_ix + 2*wall;          // 40.8
mux_oy = mux_iy + 2*wall;          // 30.8
mux_x0 = -mux_ox/2;                // -20.4
mux_y0 = -mux_oy/2;                // -15.4
mux_h = floor_t + mux_ih;          // 17.8

divider_x0 = mux_ix/2;             // 18.0, mux cavity's +X wall face
pod_x0 = divider_x0 + wall;        // 20.4
pod_x1 = pod_x0 + pod_ix;          // 42.4
pod_cx = (pod_x0 + pod_x1)/2;      // 31.4
wing_x0 = divider_x0;              // 18.0
wing_x1 = pod_x1 + wall;           // 44.8
wing_ox = wing_x1 - wing_x0;       // 26.8

pods_iy = 2*pod_iy + pod_gap;      // 34.4
hum_y0 = -pods_iy/2;               // -17.2
hum_y1 = hum_y0 + pod_iy;          // -1.2
hum_cy = (hum_y0 + hum_y1)/2;      // -9.2
light_y0 = pod_gap/2;              // 1.2
light_y1 = light_y0 + pod_iy;      // 17.2
light_cy = (light_y0 + light_y1)/2;// 9.2
wing_y0 = hum_y0 - wall;           // -19.6
wing_y1 = light_y1 + wall;         // 19.6
wing_oy = wing_y1 - wing_y0;       // 39.2
wing_h = floor_t + pod_ih;         // 15.8

tb_seat = floor_t + tb_chase_h;             // 5.8
tb_inner_x0 = mux_x0 - tb_depth - tb_clr;   // -30.7
tb_x0 = tb_inner_x0 - wall;                 // -33.1
tb_half_y = tb_len/2 + tb_clr;              // 10.6
tb_chase_half_y = tb_half_y - 1.6;          // 9.0
tb_tower_half_y = tb_half_y + wall;         // 13.0

// Both sensor boards are turned -90 deg so the header row faces the internal
// tunnel and the sensing element sits toward the +X end of its pod.
sht_ox = pod_x0 + 4.0 - 1.27;
sht_oy = hum_cy + 6.0;
bh_ox = pod_x0 + 4.0 - 1.27;
bh_oy = light_cy + 6.95;

// SHT31 DFN aperture in lid-local coords (origin at pod centre). The light
// pod stays open at the surface, so the BH1750 needs no opening cut for it.
sht_vent_dx = sht_ox + 7.75 - pod_cx;
sht_vent_dy = sht_oy - 9.75 - hum_cy;

module rrect_bounds(x0, x1, y0, y1, r) {
    hull()
        for (x = [x0 + r, x1 - r], y = [y0 + r, y1 - r])
            translate([x, y]) circle(r = r);
}

module wire_tunnel(y, length = wall + 2) {
    // Rounded-top wire passage through the divider wall, running along X.
    translate([divider_x0 - 1, y, floor_t])
        rotate([0, 90, 0])
            linear_extrude(height = length)
                translate([-wire_tunnel_h, 0])
                    union() {
                        translate([0, -wire_tunnel_w/2])
                            square([wire_tunnel_h - wire_tunnel_r, wire_tunnel_w]);
                        hull()
                            for (s = [-1, 1])
                                translate([wire_tunnel_h - wire_tunnel_r,
                                           s * (wire_tunnel_w/2 - wire_tunnel_r)])
                                    circle(r = wire_tunnel_r);
                    }
}

module hub_body(bus = "hole") {
    // bus = "hole" feeds the main bus through a Ø6 wall hole;
    // bus = "terminal" adds the terminal-block tower on the -X wall instead.
    difference() {
        union() {
            // Mux bay block.
            linear_extrude(height = mux_h) rrect(mux_ox, mux_oy, corner_r);
            // Sensor wing fused onto its +X side.
            linear_extrude(height = wing_h)
                rrect_bounds(wing_x0, wing_x1, wing_y0, wing_y1, corner_r);
            // Mounting ears at both ends, flush with the floor.
            translate([wing_x1, 0, 0]) mount_tab();
            if (bus == "terminal") {
                // Terminal-block tower on the -X wall, same height as the bay.
                translate([tb_x0, -tb_tower_half_y, 0])
                    cube([mux_x0 + 0.5 - tb_x0, 2*tb_tower_half_y, mux_h]);
                translate([tb_x0, 0, 0]) scale([-1, 1, 1]) mount_tab();
            } else {
                translate([mux_x0, 0, 0]) scale([-1, 1, 1]) mount_tab();
            }
            // Mux board bosses.
            for (sx = [-1, 1], sy = [-1, 1])
                translate([sx * (mux_board_w/2 - mux_hole_inset),
                           sy * (mux_board_l/2 - mux_hole_inset), floor_t])
                    cylinder(d = mux_boss_d, h = mux_boss_h);
        }
        // Mux cavity.
        translate([0, 0, floor_t])
            linear_extrude(height = mux_ih + eps) rrect(mux_ix, mux_iy, 1);
        // Sensor pod cavities.
        for (y0 = [hum_y0, light_y0])
            translate([0, 0, floor_t])
                linear_extrude(height = pod_ih + eps)
                    rrect_bounds(pod_x0, pod_x1, y0, y0 + pod_iy, 1);
        if (bus == "terminal") {
            // Block pocket, open at the top for fitting and screwdriver access.
            translate([tb_inner_x0, -tb_half_y, tb_seat - eps])
                cube([mux_x0 - tb_inner_x0, 2*tb_half_y, mux_h - tb_seat + 2*eps]);
            // Wire chase under the seat, through the wall into the mux bay.
            translate([tb_inner_x0 + 1.2, -tb_chase_half_y, floor_t])
                cube([-17.6 - (tb_inner_x0 + 1.2), 2*tb_chase_half_y, tb_chase_h + eps]);
            // Four wire entries through the tower's outer wall.
            for (i = [0 : tb_poles - 1])
                translate([tb_x0 - eps, (i - (tb_poles - 1)/2) * tb_pitch,
                           tb_seat + tb_wire_z])
                    rotate([0, 90, 0])
                        cylinder(d = tb_wire_d, h = wall + 2*eps);
        } else {
            // Main-bus exit through the -X wall, level with the bus pin row.
            translate([mux_x0 - eps, bus_y, floor_t + 7])
                rotate([0, 90, 0]) cylinder(d = bus_d, h = wall + 2*eps);
        }
        // Internal wire tunnels into each pod.
        wire_tunnel(hum_cy);
        wire_tunnel(light_cy);
        // M3 pilot holes in the mux bosses.
        for (sx = [-1, 1], sy = [-1, 1])
            translate([sx * (mux_board_w/2 - mux_hole_inset),
                       sy * (mux_board_l/2 - mux_hole_inset), floor_t - 1])
                cylinder(d = mux_pilot_d, h = mux_boss_h + 2);
    }
}

module hum_plate() {
    // Cover plate over the humidity half of the wing, origin at pod centre.
    translate([-pod_cx, -hum_cy, 0])
        linear_extrude(height = lid_t)
            intersection() {
                rrect_bounds(wing_x0, wing_x1, wing_y0, wing_y1, corner_r);
                translate([pod_x0, wing_y0])
                    square([wing_x1 - pod_x0, -wing_y0]);
            }
}

module hum_lid() {
    // Ventilated lid for the humidity pod; local origin at pod cavity centre.
    difference() {
        union() {
            hum_plate();
            translate([0, 0, -pod_plug_h])
                linear_extrude(height = pod_plug_h)
                    rrect(pod_ix - 2*fit_clearance, pod_iy - 2*fit_clearance, 1);
        }
        // Louver over the SHT31 DFN aperture.
        for (k = [0 : vent_slots - 1])
            translate([sht_vent_dx - vent_len/2,
                       sht_vent_dy - vent_w/2 + k * vent_pitch,
                       -pod_plug_h - eps])
                cube([vent_len, vent_w, pod_plug_h + lid_t + 2*eps]);
    }
}
