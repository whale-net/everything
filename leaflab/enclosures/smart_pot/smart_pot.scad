// Smart-pot outer shell — a fluted outer extrusion around a round inner
// cavity, sized for a dark nursery-pot liner. Bottom drain and standoffs keep
// the liner out of runoff; one side carries the TCA9548A mux bay; dual shared
// dovetail mounts at the rim take the sensor clip (and a future chopstick
// holder). Dimensions in mm.
include <mount.scad>

/* [Pot] */
floor_thick = 2.4;        // Solid floor above the arched underside
bottom_arch = 4.0;        // Center lift of the dished underside; prints support-free

/* [Optional feet sockets] */
foot_sockets = true;      // 4 glue-in sockets for the printable feet
foot_socket_d = 8.0;
foot_socket_depth = 2.6;
foot_ring_d = 60;

/* [Mount points] */
mount_angles = [0, 180];  // One or both rim rails; 0 faces the mux bay

/* [Drainage] */
drain_d = 34;             // Bottom drain hole
standoff_h = 6;           // Raises the liner above runoff
standoff_d = 9;
standoff_ring_d = 64;     // Diameter across opposite standoffs
standoff_n = 4;

/* [Mux bay — TCA9548A HW-617, side mounted] */
bay_inner_w = 34;         // Y, clears the 21.4 mm board
bay_inner_h = 38;         // Z, clears the 31.5 mm board
bay_inner_depth = 20;     // X, clears the 6 mm header plus boards
bay_wall = 2.4;
board_standoff = 4.0;     // Boss height behind the mux PCB
board_w = 21.4;           // TCA9548A PCB width (short edge)
board_h = 31.5;           // TCA9548A PCB length (long edge)
board_hole_inset = 4.5;   // M3 holes, diagonal corners
screw_d = 2.8;            // M3 self-tapping pilot
// Derived: fixed bay height parked just under the rail stop shelf, with
// headroom for the roof ramp above the cavity.
bay_roof_rise = bay_inner_depth + 2 + flute_amp; // 45 deg run, crest to face
bay_z = mount_z0 - mount_stop_t - bay_roof_rise
    - (bay_inner_h/2 + bay_wall) - 0.6;
bay_top_z = bay_z + bay_inner_h/2 + bay_wall;
bay_x_back = r_crest(bay_top_z) + 2;
// Opening lip chamfer, capped so the board still passes through the opening.
bay_lip = bay_inner_h - board_h - 1;

/* [Quality] */
$fn = 96;

ear = 6; // Standoff block embed into the shell
floor_t = bottom_arch + floor_thick; // Interior floor height


module inner_cavity() {
    // Round conical cavity, slightly extended past the rim so the cut is clean.
    r0 = r_in(floor_t);
    r1 = r_in(liner_h + 1);
    translate([0, 0, floor_t])
        linear_extrude(height = liner_h + 1 - floor_t, scale = r1/r0)
            circle(r = r0);
}

module bottom_arch_cut() {
    // Air under the dished underside: lowest at the outer rim, raised in the
    // center so the base never sits flat in runoff.
    cut_r = r_in(0) + wall;
    z_ext = 12;
    rotate_extrude($fn = 96)
        polygon([
            [0, -z_ext],
            [cut_r * (bottom_arch + z_ext) / bottom_arch, -z_ext],
            [cut_r, 0],
            [0, bottom_arch],
        ]);
}

module foot_socket_cuts() {
    if (foot_sockets) {
        cut_r = r_in(0) + wall;
        for (i = [0 : 3]) {
            a = 45 + 90*i;
            x = foot_ring_d/2 * cos(a);
            y = foot_ring_d/2 * sin(a);
            z_surf = bottom_arch * (1 - foot_ring_d/2 / cut_r);
            translate([x, y, z_surf - 1])
                cylinder(d = foot_socket_d, h = foot_socket_depth + 1 + eps);
        }
    }
}

module standoffs() {
    for (i = [0 : standoff_n - 1])
        translate([standoff_ring_d/2 * cos(360*i/standoff_n),
                   standoff_ring_d/2 * sin(360*i/standoff_n), floor_t])
            cylinder(d = standoff_d, h = standoff_h);
}

module bay_solid() {
    // Starts deep inside the wall; the round cavity trims the inside later.
    x0 = r_in(bay_z) - 2;
    x1 = bay_x_back + bay_inner_depth;
    ow = bay_inner_w + 2*bay_wall;
    oh = bay_inner_h + 2*bay_wall;
    roof_x0 = r_mid(bay_top_z);
    translate([x0, -ow/2, bay_z - oh/2]) cube([x1 - x0, ow, oh]);
    // 45 deg roof from the shell out to the bay face, so the bay carries
    // itself when the pot prints rim-down.
    translate([0, ow/2, bay_top_z])
        rotate([90, 0, 0])
            linear_extrude(height = ow)
                polygon([[roof_x0, 0], [x1, 0], [x1, bay_roof_rise]]);
    // Screw bosses around the four M3 holes.
    for (sy = [-1, 1], sz = [-1, 1])
        translate([bay_x_back, sy * (board_w/2 - board_hole_inset),
                   bay_z + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = 6.5, h = board_standoff);
}

module bay_cavity() {
    translate([bay_x_back, -bay_inner_w/2, bay_z - bay_inner_h/2])
        cube([bay_inner_depth + eps, bay_inner_w, bay_inner_h]);
    // Chamfer the opening's lower lip: shortens the overhang the cavity floor
    // leaves on a rim-down print.
    translate([0, bay_inner_w/2, bay_z - bay_inner_h/2])
        rotate([90, 0, 0])
            linear_extrude(height = bay_inner_w)
                polygon([[bay_x_back + bay_inner_depth - bay_lip, 0],
                         [bay_x_back + bay_inner_depth + 1, 0],
                         [bay_x_back + bay_inner_depth + 1, bay_lip]]);
}

module bay_holes() {
    for (sy = [-1, 1], sz = [-1, 1])
        translate([bay_x_back + board_standoff - 6,
                   sy * (board_w/2 - board_hole_inset),
                   bay_z + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = screw_d, h = 6 + eps);
    // Wire exits in the bay floor: two sensor leads and the soil probe.
    for (y = [-9, 0, 9])
        translate([bay_x_back + 8, y, bay_z - bay_inner_h/2 - bay_wall - eps])
            cylinder(d = (y == 0 ? 6 : 4.2), h = bay_wall + 2*eps);
    // Bay floor vent slots.
    for (y = [-10 : 5 : 10])
        translate([bay_x_back + 15, y - 1.5,
                   bay_z - bay_inner_h/2 - bay_wall - eps])
            cube([2, 3, bay_wall + 2*eps]);
}

module smart_pot() {
    color("burlywood") {
        difference() {
            union() {
                pot_outer_solid();
                bay_solid();
                for (a = mount_angles)
                    mount_at(a) mount_rail();
            }
            inner_cavity();
            bottom_arch_cut();
            foot_socket_cuts();
            translate([0, 0, -eps]) cylinder(d = drain_d, h = floor_t + 2*eps);
            bay_cavity();
            bay_holes();
        }
        standoffs();
    }
}

// Standalone render; scenario files set SMART_POT_SCENARIO before including.
if (is_undef(SMART_POT_SCENARIO)) smart_pot();
