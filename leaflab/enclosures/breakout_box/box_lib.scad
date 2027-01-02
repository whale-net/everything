// Parametric breakout enclosure library.
//
// A box with a friction-fit lid, tape/Command-strip mounting ears on the
// short ends, and an optional slotted lid for air/light access.
// All dimensions are millimetres.

wall = 2.4;
floor_t = 1.8;
lid_t = 1.8;
fit_clearance = 0.3;
corner_r = 3;
plug_h = 2.4;

tab_w = 12;
tab_out = 8;
tab_t = 1.6;
tab_slot = 4.2;

eps = 0.05;

module rrect(w, h, r) {
    hull()
        for (x = [-w/2 + r, w/2 - r], y = [-h/2 + r, h/2 - r])
            translate([x, y]) circle(r = r);
}

module mount_tab() {
    // One ear, flush with the box floor, with a slot for tape or a zip tie.
    // Its root reaches into the wall at x < 0 so the two fuse solid.
    difference() {
        hull() {
            translate([-wall/2, -tab_w/2, 0])
                cube([tab_out + wall/2, tab_w, tab_t]);
            translate([tab_out - 1, -tab_w/2 + 2, 0]) cylinder(r = 2, h = tab_t);
            translate([tab_out - 1, tab_w/2 - 2, 0]) cylinder(r = 2, h = tab_t);
        }
        translate([tab_out - 2 - 5.5, -tab_slot/2, -eps])
            cube([5.5, tab_slot, tab_t + 2*eps]);
    }
}

module breakout_box(ix, iy, ih) {
    // ix/iy/ih are the inner cavity dimensions (open top).
    ow = ix + 2*wall;
    oh = iy + 2*wall;
    translate([0, 0, 0]) union() {
        difference() {
            linear_extrude(height = floor_t + ih) rrect(ow, oh, corner_r);
            translate([0, 0, floor_t])
                linear_extrude(height = ih + eps) rrect(ix, iy, 1);
        }
        for (s = [-1, 1])
            translate([s * ow/2, 0, 0]) scale([s, 1, 1]) mount_tab();
    }
}

module breakout_lid(ix, iy, vents = false) {
    // Friction-fit lid; plug points down at z < 0, cover plate at z >= 0.
    ow = ix + 2*wall;
    oh = iy + 2*wall;
    difference() {
        union() {
            linear_extrude(height = lid_t) rrect(ow, oh, corner_r);
            translate([0, 0, -plug_h])
                linear_extrude(height = plug_h)
                    rrect(ix - 2*fit_clearance, iy - 2*fit_clearance, 1);
        }
        if (vents) {
            n = 4;
            span = min(ix - 10, iy - 4, 14);
            for (i = [0 : n - 1])
                translate([-ix/2 + 5 + i * (ix - 10) / (n - 1),
                           -span/2, -plug_h - eps])
                    cube([2.2, span, plug_h + lid_t + 2*eps]);
        }
    }
}
