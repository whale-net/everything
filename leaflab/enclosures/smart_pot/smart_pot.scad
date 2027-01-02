// Smart-pot outer shell — a fluted outer extrusion around a round inner
// cavity, sized for a dark nursery-pot liner. Prints upright (base first) with
// no supports: the rim rail undersides are 45° chamfers. Dovetail expansion
// rails at the rim take add-on modules (the sensor box with its merged mux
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

/* [Drainage] */
drain_d = 34;             // Bottom drain hole
standoff_h = 6;           // Raises the liner above runoff
standoff_d = 9;
standoff_ring_d = 64;     // Diameter across opposite standoffs
standoff_n = 4;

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

module smart_pot() {
    color("burlywood") {
        difference() {
            union() {
                pot_outer_solid();
                for (a = mount_angles)
                    mount_at(a) mount_rail();
            }
            inner_cavity();
            bottom_arch_cut();
            foot_socket_cuts();
            translate([0, 0, -eps]) cylinder(d = drain_d, h = floor_t + 2*eps);
        }
        standoffs();
    }
}

// Standalone render; scenario files set SMART_POT_SCENARIO before including.
if (is_undef(SMART_POT_SCENARIO)) smart_pot();
