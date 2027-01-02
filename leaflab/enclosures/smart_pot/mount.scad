// Shared smart-pot geometry and latch mount.
//
// Included by the pot and any rim accessory (for example a chopstick light
// holder) so they all mate to the same fluted profile and the same dovetail
// rail. All dimensions are millimetres.

/* [Shared pot profile] */
// Offered on both smart_pot and its accessories; ranges in customizer notation.
liner_base_d = 90;        // [75:5:150]
liner_top_d = 120;        // [105:5:200]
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
mount_stop_over = 2;      // Stop shelf overhang past the rail face
// Number of rim rails: 0 none, 1 on the mux side, 2 on opposite sides.
mount_count = 2;          // [0:1:2]
mount_angles = [for (i = [0 : mount_count - 1]) i * 180];

eps = 0.05;

// Never narrows upward, so a liner can always drop in from the top.
wall_slope = max(0, liner_top_d - liner_base_d)/2 / liner_h;
wall_tilt = atan(wall_slope);  // Lean of the wall from vertical, degrees
// Drop per mm outward of a face that prints at 45° once tilted with the wall.
chamfer_k = tan(45 + wall_tilt);

function r_in(z) = liner_base_d/2 + liner_clearance + wall_slope * z;
function r_mid(z) = r_in(z) + wall + flute_amp;
function r_crest(z) = r_mid(z) + flute_amp;

function wavy_ring(z, base, amp) = [
    for (i = [0 : profile_n - 1])
        let (a = i * 360 / profile_n, r = base + amp * cos(flutes * a))
        [r * cos(a), r * sin(a), z]
];

module pot_outer_solid(grow = 0, h = liner_h) {
    // Fluted frustum. grow adds clearance for parts that mate to the shell;
    // h past liner_h continues the wall above the rim.
    n = profile_n;
    pts = concat(wavy_ring(0, r_mid(0) + grow, flute_amp),
                 wavy_ring(h, r_mid(h) + grow, flute_amp));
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

module mount_dovetail() {
    // The part of the rail that stands proud of the shell. Its bottom face
    // rests entirely on the stop shelf.
    linear_extrude(height = mount_rail_h) polygon(rail_profile());
}

module mount_stop_shelf() {
    // Flat seating top at z = 0; the underside runs back to the shell at 45°
    // from vertical in print orientation.
    x0 = -mount_embed;
    x1 = mount_rail_t + mount_stop_over;
    rotate([90, 0, 0])
        linear_extrude(height = mount_rail_w + 2*mount_stop_over, center = true)
            polygon([[x0, -(x1 - x0)*chamfer_k], [x1, 0], [x0, 0]]);
}

module mount_rail() {
    // Positive rail in the mount_at frame. Prints with the pot, base first,
    // without supports.
    translate([-mount_embed, -mount_rail_neck/2, 0])
        cube([mount_embed, mount_rail_neck, mount_rail_h]);
    mount_dovetail();
    mount_stop_shelf();
}

module mount_at(angle = 0) {
    // Local frame of a mount at `angle` around Z: origin on the flute crest at
    // rail-bottom height, +X square out from the wall, +Z up along the wall.
    rotate([0, 0, angle])
        translate([r_crest(mount_z0), 0, mount_z0])
            rotate([0, wall_tilt, 0]) children();
}

module pot_in_mount_frame(angle = 0) {
    // Inverse of mount_at: brings pot geometry into the mount's local frame.
    rotate([0, -wall_tilt, 0])
        translate([-r_crest(mount_z0), 0, -mount_z0])
            rotate([0, 0, -angle]) children();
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
