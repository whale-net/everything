// Fused bottom sensor box: shared dimensions for the pot shell and its
// friction-fit lid. Local frame: +X outward from the pot, +Y tangent, +Z up
// from the pot base. All dimensions are millimetres.

/* [Fused sensor box] */
sbox_angle = 90;          // Sits between the two rim mounts, on the bay's +Y side
sbox_wall = 2.4;
sbox_floor = 2.4;
sbox_inner_w = 34;        // Tangent width of the sensor cavity
sbox_nook_h = 13;         // Cavity height above the floor
sbox_depth = 12;          // Cavity depth from the pot wall to the opening
sbox_fit = 0.3;
sbox_plug_h = 2.4;
sbox_lid_t = 2.4;

sbox_eps = 0.05;
sbox_ow = sbox_inner_w + 2*sbox_wall;
sbox_h = sbox_floor + sbox_nook_h + sbox_wall;
// Opening plane sits just outside the shell crest at the box top.
sbox_cav0 = 0.5;
sbox_front = sbox_cav0 + sbox_depth;

module sbox_solid() {
    // Solid block fused into the shell; the cavity is cut by the pot.
    translate([-30, -sbox_ow/2, 0])
        cube([sbox_front + 30, sbox_ow, sbox_h]);
}

module sbox_cavity() {
    // Sensor cavity, open outward for the friction-fit lid.
    translate([sbox_cav0, -sbox_inner_w/2, sbox_floor])
        cube([sbox_depth + sbox_eps, sbox_inner_w, sbox_nook_h]);
}

module sbox_cable_exits() {
    // Cables leave through the top wall and run up to the mux bay ports.
    for (y = [-10, 8])
        translate([sbox_cav0 + sbox_depth/2, y, sbox_floor + sbox_nook_h - 1])
            cylinder(d = 4.5, h = sbox_wall + 2);
    translate([sbox_cav0 + sbox_depth/2, -1, sbox_floor + sbox_nook_h - 1])
        cylinder(d = 6, h = sbox_wall + 2);
}

module sbox_lid() {
    // Friction-fit lid: plate at z >= 0, plug at z < 0 pointing into the box.
    // Local X is the vertical (opening height) axis, local Y the tangent width.
    difference() {
        union() {
            linear_extrude(height = sbox_lid_t)
                square([sbox_h, sbox_ow], center = true);
            translate([0, 0, -sbox_plug_h])
                linear_extrude(height = sbox_plug_h + sbox_eps)
                    square([sbox_nook_h - 2*sbox_fit,
                            sbox_inner_w - 2*sbox_fit], center = true);
        }
        // Vent slots so air and light reach the SHT31-D and BH1750.
        for (i = [-1, 0, 1])
            translate([i * 4 - 1, -(sbox_inner_w - 10)/2,
                       -sbox_plug_h - sbox_eps])
                cube([2, sbox_inner_w - 10,
                      sbox_plug_h + sbox_lid_t + 2*sbox_eps]);
    }
}
