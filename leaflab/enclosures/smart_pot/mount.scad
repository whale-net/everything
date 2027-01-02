// Shared smart-pot geometry and latch mount.
//
// Included by the pot, the sensor clip, and any future rim accessory (for
// example the chopstick light holder) so they all mate to the same profile and
// the same dovetail rail.
// All dimensions are millimetres.

/* [Shared pot profile] */
// Offered on both smart_pot and sensor_clip; ranges in customizer notation.
liner_base_d = 90;        // [75:5:95]
liner_top_d = 120;        // [105:5:145]
liner_h = 100;            // [80:5:130]
liner_clearance = 1.5;
wall = 2.4;
flutes = 12;
flute_amp = 3.0;
profile_n = 288;

/* [Shared latch mount] */
// Derived so the rail keeps its distance below the rim at every liner height.
mount_z0 = liner_h - 18;
mount_rail_h = 14;
mount_rail_t = 4.0;       // Protrusion from the shell
mount_rail_w = 20;        // Dovetail width at the outer face
mount_rail_neck = 14;     // Dovetail width at the shell
mount_clearance = 0.35;
// Deeper than the flute valley (2 * flute_amp) so the shank fuses to the
// shell everywhere, without reaching through the inner wall.
mount_embed = 2*flute_amp + wall/2;  // Rail embed into the shell
mount_stop_t = 2;         // Bottom stop shelf thickness
mount_stop_over = 2;      // Stop shelf overhang past the rail face

eps = 0.05;

function r_in(z) = liner_base_d/2 + liner_clearance
    + ((liner_top_d - liner_base_d)/2) * z / liner_h;
function r_mid(z) = r_in(z) + wall + flute_amp;
function r_crest(z) = r_mid(z) + flute_amp;

function wavy_ring(z, base, amp) = [
    for (i = [0 : profile_n - 1])
        let (a = i * 360 / profile_n, r = base + amp * cos(flutes * a))
        [r * cos(a), r * sin(a), z]
];

module pot_outer_solid(grow = 0) {
    // Fluted frustum. grow adds clearance for parts that mate to the shell.
    n = profile_n;
    pts = concat(wavy_ring(0, r_mid(0) + grow, flute_amp),
                 wavy_ring(liner_h, r_mid(liner_h) + grow, flute_amp));
    faces = concat(
        [for (i = [0 : n - 1]) let (j = (i + 1) % n) [i, n + i, n + j, j]],
        [[for (i = [0 : n - 1]) i]],
        [[for (i = [n - 1 : -1 : 0]) n + i]]
    );
    polyhedron(points = pts, faces = faces);
}

function rail_profile() = [
    [0, -mount_rail_neck/2],
    [mount_rail_t, -mount_rail_w/2],
    [mount_rail_t, mount_rail_w/2],
    [0, mount_rail_neck/2],
];

module mount_rail() {
    // Positive rail. Local origin is on the pot crest at rail-bottom height;
    // +X points outward from the pot, +Z is up.
    translate([-mount_embed, -mount_rail_neck/2, 0])
        cube([mount_embed, mount_rail_neck, mount_rail_h]);
    linear_extrude(height = mount_rail_h) polygon(rail_profile());
    // Stop shelf the accessory sits on.
    translate([-mount_embed, -(mount_rail_w/2 + mount_stop_over), -mount_stop_t])
        cube([mount_embed + mount_rail_t + mount_stop_over,
              mount_rail_w + 2*mount_stop_over, mount_stop_t]);
}

module mount_at(angle = 0) {
    // Positions children in the local frame of a mount at `angle` around Z.
    r = r_crest(mount_z0);
    translate([r * cos(angle), r * sin(angle), mount_z0])
        rotate([0, 0, angle]) children();
}

module mount_socket_cut(height = 30) {
    // Negative dovetail channel. Extrude the full accessory height so it can
    // slide down over the rail from above. The rail's embedded shank shows
    // through the flute valleys, so clear it too.
    translate([0, 0, -eps])
        linear_extrude(height = height + 2*eps)
            offset(delta = mount_clearance) union() {
                polygon(rail_profile());
                translate([-mount_embed, -mount_rail_neck/2])
                    square([mount_embed, mount_rail_neck]);
            };
}
