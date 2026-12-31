// Smart-pot outer shell — a fluted outer extrusion around a round inner
// cavity, sized for a dark nursery-pot liner. Bottom drain and standoffs keep
// the liner out of runoff; one side carries the TCA9548A mux bay plus dedicated
// raised pods for the SHT31-D and BH1750; the opposite side has a
// chopstick-sized hole for an elevated light sensor. Dimensions in mm.

/* [Pot] */
liner_base_d = 90;        // Liner pot bottom diameter
liner_top_d = 120;        // Liner pot top diameter
liner_h = 100;            // Liner pot height
liner_clearance = 1.5;    // Radial gap between liner and round cavity
wall = 2.4;               // Minimum wall at the flute troughs
floor_thick = 2.4;        // Solid floor above the arched underside
bottom_arch = 4.0;        // Center lift of the dished underside; prints support-free
flutes = 12;              // Wavy lobes of the outer extrusion
flute_amp = 3.0;          // Lobe depth, crest to trough
profile_n = 288;          // Profile resolution

/* [Optional feet sockets] */
foot_sockets = true;      // 4 glue-in sockets for the printable feet
foot_socket_d = 8.0;
foot_socket_depth = 2.6;
foot_ring_d = 60;

/* [Drainage] */
drain_d = 34;             // Bottom drain hole
standoff_h = 6;           // Raises the liner above runoff
standoff_d = 9;
standoff_ring_d = 64;     // Diameter across opposite standoffs
standoff_n = 4;

/* [Mux bay — TCA9548A HW-617, side mounted] */
bay_z = 58;
bay_inner_w = 34;         // Y, clears the 21.4 mm board
bay_inner_h = 38;         // Z, clears the 31.5 mm board
bay_inner_depth = 20;     // X, clears the 6 mm header plus boards
bay_wall = 2.4;
board_standoff = 4.0;     // Boss height behind the mux PCB
board_w = 21.4;           // TCA9548A PCB width (short edge)
board_h = 31.5;           // TCA9548A PCB length (long edge)
board_hole_inset = 4.5;   // M3 holes, diagonal corners
screw_d = 2.8;            // M3 self-tapping pilot

/* [Dedicated sensor pods — raised above the shell] */
pod_gap = 4.0;            // Air/water gap between shell crest and pod back
pod_wall = 2.0;
sht_z = 22;
sht_inner_w = 14;         // SHT31-D is 12 x 10
sht_inner_h = 12;
sht_inner_d = 7;
light_z = 90;
light_inner_w = 17;       // BH1750 is 13.9 x 10.5
light_inner_h = 13;
light_inner_d = 6;

/* [Chopstick socket — vertical, opposite side] */
chop_d = 8.2;             // Fits a standard 7-8 mm chopstick
chop_socket_outer_d = 14;
chop_socket_top = 4;      // Protrudes above the rim
chop_socket_len = 42;     // Depth of the blind bore

/* [Quality] */
$fn = 96;

eps = 0.05;
ear = 6; // Standoff block embed into the shell
floor_t = bottom_arch + floor_thick; // Interior floor height

function r_in(z) = liner_base_d/2 + liner_clearance
    + ((liner_top_d - liner_base_d)/2) * z / liner_h;
function r_mid(z) = r_in(z) + wall + flute_amp;
function r_crest(z) = r_mid(z) + flute_amp;

function wavy_ring(z, base, amp) = [
    for (i = [0 : profile_n - 1])
        let (a = i * 360 / profile_n,
             r = base + amp * cos(flutes * a))
        [r * cos(a), r * sin(a), z]
];

module outer_solid() {
    // Straight-walled loft between the bottom and top wavy rings.
    n = profile_n;
    pts = concat(wavy_ring(0, r_mid(0), flute_amp),
                 wavy_ring(liner_h, r_mid(liner_h), flute_amp));
    faces = concat(
        [for (i = [0 : n - 1]) let (j = (i + 1) % n) [i, n + i, n + j, j]],
        [[for (i = [0 : n - 1]) i]],
        [[for (i = [n - 1 : -1 : 0]) n + i]]
    );
    polyhedron(points = pts, faces = faces);
}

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
    x_back = r_crest(bay_z + bay_inner_h/2 + bay_wall) + 2;
    x1 = x_back + bay_inner_depth;
    ow = bay_inner_w + 2*bay_wall;
    oh = bay_inner_h + 2*bay_wall;
    translate([x0, -ow/2, bay_z - oh/2]) cube([x1 - x0, ow, oh]);
    // Screw bosses around the four M3 holes.
    for (sy = [-1, 1], sz = [-1, 1])
        translate([x_back, sy * (board_w/2 - board_hole_inset),
                   bay_z + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = 6.5, h = board_standoff);
}

module bay_cavity() {
    x_back = r_crest(bay_z + bay_inner_h/2 + bay_wall) + 2;
    translate([x_back, -bay_inner_w/2, bay_z - bay_inner_h/2])
        cube([bay_inner_depth + eps, bay_inner_w, bay_inner_h]);
}

module bay_holes() {
    x_back = r_crest(bay_z + bay_inner_h/2 + bay_wall) + 2;
    for (sy = [-1, 1], sz = [-1, 1])
        translate([x_back + board_standoff - 6,
                   sy * (board_w/2 - board_hole_inset),
                   bay_z + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = screw_d, h = 6 + eps);
    // Wire exits in the bay floor: two sensor leads and the soil probe.
    for (y = [-9, 0, 9])
        translate([x_back + 8, y, bay_z - bay_inner_h/2 - bay_wall - eps])
            cylinder(d = (y == 0 ? 6 : 4.2), h = bay_wall + 2*eps);
    // Bay floor vent slots.
    for (y = [-10 : 5 : 10])
        translate([x_back + 15, y - 1.5,
                   bay_z - bay_inner_h/2 - bay_wall - eps])
            cube([2, 3, bay_wall + 2*eps]);
}

module sensor_pod(iw, ih, id, z, cable_d) {
    // Dedicated open-front nook held pod_gap above the fluted shell on a
    // central standoff block, with a roof overhang and floor drain slots.
    x_surf = r_crest(z + ih/2 + pod_wall);
    x_back = x_surf + pod_gap;
    x_front = x_back + id;
    ow = iw + 2*pod_wall;
    oh = ih + 2*pod_wall;
    // Outer body and roof overhang.
    translate([x_back - pod_wall, -ow/2, z - oh/2])
        cube([id + pod_wall, ow, oh]);
    translate([x_front, -ow/2, z + ih/2])
        cube([3, ow, pod_wall]);
    // Standoff block tying the pod back to the shell.
    translate([x_surf - ear, -5, z - 4])
        cube([pod_gap + ear, 10, 8]);
}

module sensor_pod_cavity(iw, ih, id, z) {
    x_back = r_crest(z + ih/2 + pod_wall) + pod_gap;
    translate([x_back, -iw/2, z - ih/2])
        cube([id + eps, iw, ih]);
}

module sensor_pod_holes(iw, ih, id, z, cable_d) {
    x_back = r_crest(z + ih/2 + pod_wall) + pod_gap;
    z_floor = z - ih/2 - pod_wall - eps;
    // Cable exit in the floor.
    translate([x_back + id*0.35, 0, z_floor])
        cylinder(d = cable_d, h = pod_wall + 2*eps);
    // Floor drain slots either side of the cable exit.
    for (y = [-iw/4 - 0.8, iw/4 - 0.8])
        translate([x_back + 1.5, y, z_floor])
            cube([id - 3, 1.6, pod_wall + 2*eps]);
}

module chopstick_socket() {
    // Vertical tube fused to the rim on the -X crest so a chopstick stands
    // straight up above the plant.
    cx = -r_crest(liner_h);
    z0 = liner_h - chop_socket_len - 6;
    z1 = liner_h + chop_socket_top;
    translate([cx, 0, z0])
        cylinder(d = chop_socket_outer_d, h = z1 - z0);
}

module chopstick_bore() {
    cx = -r_crest(liner_h);
    z_top = liner_h + chop_socket_top + eps;
    translate([cx, 0, z_top - chop_socket_len])
        cylinder(d = chop_d, h = chop_socket_len + eps);
}

module smart_pot() {
    color("burlywood") {
        difference() {
            union() {
                outer_solid();
                bay_solid();
                sensor_pod(sht_inner_w, sht_inner_h, sht_inner_d, sht_z, 4.5);
                sensor_pod(light_inner_w, light_inner_h, light_inner_d, light_z, 4.5);
                chopstick_socket();
            }
            inner_cavity();
            bottom_arch_cut();
            foot_socket_cuts();
            translate([0, 0, -eps]) cylinder(d = drain_d, h = floor_t + 2*eps);
            bay_cavity();
            bay_holes();
            sensor_pod_cavity(sht_inner_w, sht_inner_h, sht_inner_d, sht_z);
            sensor_pod_holes(sht_inner_w, sht_inner_h, sht_inner_d, sht_z, 4.5);
            sensor_pod_cavity(light_inner_w, light_inner_h, light_inner_d, light_z);
            sensor_pod_holes(light_inner_w, light_inner_h, light_inner_d, light_z, 4.5);
            chopstick_bore();
        }
        standoffs();
    }
}

// Standalone render.
smart_pot();
