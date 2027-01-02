// Smart-pot outer shell — a fluted outer extrusion around a round inner
// cavity, sized for a dark nursery-pot liner. Prints upright (base first) with
// no supports: every protruding feature has a 45° underside chamfer. One side
// carries the TCA9548A mux bay with side cable slots; the fused bottom sensor
// box holds the SHT31-D and BH1750 behind a friction-fit lid; optional shared
// dovetail rails at the rim take future accessories. Dimensions in mm.
include <mount.scad>
include <ports.scad>
include <sbox.scad>

/* [Pot] */
floor_thick = 2.4;        // Solid floor above the arched underside
bottom_arch = 4.0;        // Center lift of the dished underside; prints support-free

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
bay_inner_w = 34;         // Y, clears the 21.4 mm board
bay_inner_h = 38;         // Z, clears the 31.5 mm board
bay_inner_depth = 20;     // X, clears the 6 mm header plus board
bay_wall = 2.4;
board_standoff = 4.0;     // Boss height behind the mux PCB
board_w = 21.4;           // TCA9548A PCB width (short edge)
board_h = 31.5;           // TCA9548A PCB length (long edge)
board_hole_inset = 4.5;   // M3 holes, diagonal corners
screw_d = 2.8;            // M3 self-tapping pilot

// Derived: the bay's top wall hangs just under the rail stop shelf, and its
// underside is a 45° chamfer from the shell out to the bay face.
bay_top_z = mount_z0 - mount_stop_t - 1.0;
bay_z = bay_top_z - (bay_inner_h/2 + bay_wall);
bay_x_back = r_crest(bay_top_z) + 2;
bay_outer_x = bay_x_back + bay_inner_depth;
bay_ow = bay_inner_w + 2*bay_wall;
bay_oh = bay_inner_h + 2*bay_wall;
bay_bottom_z = bay_z - bay_oh/2;
bay_cav0 = bay_x_back + board_standoff;
port_x = bay_x_back + bay_inner_depth/2 + board_standoff/2;

/* [Quality] */
$fn = 96;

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
    x1 = bay_outer_x;
    ow = bay_ow;
    oh = bay_oh;
    translate([x0, -ow/2, bay_z - oh/2]) cube([x1 - x0, ow, oh]);
    // 45° underside chamfer from the shell out to the bay face, so the bay
    // prints upright without supports.
    xc = r_mid(bay_bottom_z) - 1;
    run = x1 - xc;
    translate([0, ow/2, bay_bottom_z])
        rotate([90, 0, 0])
            linear_extrude(height = ow)
                polygon([[xc, -run], [x1, 0], [xc, 0]]);
    // Screw bosses around the four M3 holes.
    for (sy = [-1, 1], sz = [-1, 1])
        translate([bay_x_back, sy * (board_w/2 - board_hole_inset),
                   bay_z + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = 6.5, h = board_standoff);
}

module bay_cavity() {
    translate([bay_cav0, -bay_inner_w/2, bay_z - bay_inner_h/2])
        cube([bay_outer_x - bay_cav0 + eps, bay_inner_w, bay_inner_h]);
}

module bay_side_slot(yside, xc, zc, w, h) {
    // Cuts one port through one side wall of the bay.
    y = yside > 0 ? bay_inner_w/2 - 0.5
                  : -(bay_inner_w/2 + bay_wall) - 0.5;
    translate([xc - w/2, y, zc - h/2])
        cube([w, bay_wall + 1, h]);
}

module bay_slots() {
    // Cable slots on both walls, and one special larger power-in slot on the
    // -Y wall between the two cable slots.
    for (ys = [-1, 1], zs = [-1, 1])
        bay_side_slot(ys, port_x,
                      bay_z + zs * (bay_inner_h/2 - port_h/2 - 2.5),
                      port_w, port_h);
    bay_side_slot(-1, port_x, bay_z, power_w, power_h);
}

module bay_screw_holes() {
    for (sy = [-1, 1], sz = [-1, 1])
        translate([bay_cav0 - 6,
                   sy * (board_w/2 - board_hole_inset),
                   bay_z + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = screw_d, h = 6 + eps);
}

module sbox_at() {
    // Places the fused bottom sensor box at sbox_angle around the pot.
    r = r_crest(sbox_h);
    translate([r * cos(sbox_angle), r * sin(sbox_angle), 0])
        rotate([0, 0, sbox_angle]) children();
}

module smart_pot() {
    color("burlywood") {
        difference() {
            union() {
                pot_outer_solid();
                bay_solid();
                sbox_at() sbox_solid();
                for (a = mount_angles)
                    mount_at(a) mount_rail();
            }
            inner_cavity();
            bottom_arch_cut();
            foot_socket_cuts();
            translate([0, 0, -eps]) cylinder(d = drain_d, h = floor_t + 2*eps);
            bay_cavity();
            bay_slots();
            bay_screw_holes();
            sbox_at() {
                sbox_cavity();
                sbox_cable_exits();
            }
        }
        standoffs();
    }
}

// Standalone render; scenario files set SMART_POT_SCENARIO before including.
if (is_undef(SMART_POT_SCENARIO)) smart_pot();
