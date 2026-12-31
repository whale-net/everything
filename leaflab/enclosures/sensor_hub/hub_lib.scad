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
pod_ih = 14;            // header posts end 1.5 mm below the lid plug
pod_gap = wall;         // divider between the two pods

/* [Wiring] */
wire_tunnel_w = 6;
wire_tunnel_h = 6;
wire_tunnel_r = 2;
bus_d = 6;
bus_y = -8.5;           // lines up with the mux main-bus pin row

/* [Lid openings] */
vent_len = 12;
vent_w = 2.2;
vent_pitch = 3.4;
vent_slots = 3;
light_win_d = 8;
light_cone_d = light_win_d + 5;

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

// Both sensor boards are turned -90 deg so the header row faces the internal
// tunnel and the sensing element sits toward the +X end of its pod.
sht_ox = pod_x0 + 4.0 - 1.27;
sht_oy = hum_cy + 6.0;
bh_ox = pod_x0 + 4.0 - 1.27;
bh_oy = light_cy + 6.95;

// Sensing element positions in lid-local coords (origin at pod centre).
sht_vent_dx = sht_ox + 7.75 - pod_cx;   // SHT31 DFN aperture
sht_vent_dy = sht_oy - 9.75 - hum_cy;
bh_win_dx = bh_ox + 6.5 - pod_cx;       // BH1750 optical window
bh_win_dy = bh_oy - 6.95 - light_cy;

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

module hub_body() {
    difference() {
        union() {
            // Mux bay block.
            linear_extrude(height = mux_h) rrect(mux_ox, mux_oy, corner_r);
            // Sensor wing fused onto its +X side.
            linear_extrude(height = wing_h)
                rrect_bounds(wing_x0, wing_x1, wing_y0, wing_y1, corner_r);
            // Mounting ears at both ends, flush with the floor.
            translate([mux_x0, 0, 0]) scale([-1, 1, 1]) mount_tab();
            translate([wing_x1, 0, 0]) mount_tab();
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
        // Main-bus exit through the -X wall, level with the bus pin row.
        translate([mux_x0 - eps, bus_y, floor_t + 7])
            rotate([0, 90, 0]) cylinder(d = bus_d, h = wall + 2*eps);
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

module hub_pod_plate(cy, side) {
    // Lid plate for one pod, from the mux wall to the wing's outer edge.
    // Local frame origin is the pod cavity centre.
    y0 = side < 0 ? wing_y0 : 0;
    y1 = side < 0 ? 0 : wing_y1;
    translate([-pod_cx, -cy, 0])
        linear_extrude(height = lid_t)
            intersection() {
                rrect_bounds(wing_x0, wing_x1, wing_y0, wing_y1, corner_r);
                translate([pod_x0, y0]) square([wing_x1 - pod_x0, y1 - y0]);
            }
}

module hum_lid() {
    // Ventilated lid for the humidity pod; local origin at pod cavity centre.
    difference() {
        union() {
            hub_pod_plate(hum_cy, -1);
            translate([0, 0, -plug_h])
                linear_extrude(height = plug_h)
                    rrect(pod_ix - 2*fit_clearance, pod_iy - 2*fit_clearance, 1);
        }
        // Louver over the SHT31 DFN aperture.
        for (k = [0 : vent_slots - 1])
            translate([sht_vent_dx - vent_len/2,
                       sht_vent_dy - vent_w/2 + k * vent_pitch,
                       -plug_h - eps])
                cube([vent_len, vent_w, plug_h + lid_t + 2*eps]);
    }
}

module light_lid() {
    // Lid for the light pod with an open window over the BH1750 optics.
    difference() {
        union() {
            hub_pod_plate(light_cy, 1);
            translate([0, 0, -plug_h])
                linear_extrude(height = plug_h)
                    rrect(pod_ix - 2*fit_clearance, pod_iy - 2*fit_clearance, 1);
        }
        translate([bh_win_dx, bh_win_dy, -plug_h - eps])
            cylinder(d = light_win_d, h = plug_h + lid_t + 2*eps);
        // Inner cone widens the window's acceptance angle toward the sensor.
        translate([bh_win_dx, bh_win_dy, -plug_h])
            cylinder(h = plug_h - 0.6, d1 = light_cone_d, d2 = light_win_d);
    }
}
