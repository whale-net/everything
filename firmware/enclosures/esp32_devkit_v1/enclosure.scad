// Millimeters. Component side up, USB at -Y, wire exit at +X.
/* [Board] */
pcb_width = 28.5;
pcb_length = 51.5;
pcb_thickness = 1.6;
header_tail_length = 4.8; // Solder tails below the PCB.
headroom = 17.2; // From PCB top to lid underside.

/* [Tolerance] Tune these for your printer instead of scaling the STL. */
pcb_clearance = 1.0; // Cavity slack per board edge, also clears the rim ring.
pcb_length_clearance = 1.4; // Extra slack per short end; some clones run long.
pin_clearance = 0.4; // Extra space under the header tails.
tongue_gap = 0.2; // Lid inner wall to base tongue.
pocket_clearance = 0.25; // Pocket slack around the barb.
latch_clearance = 0.3; // Free play beside the cantilever tabs.

usb_width = 13; // Clears the plug overmold, not the whole case bay.
usb_height = 6.5;
usb_x = 0;
usb_above_pcb = 1.65; // Port center above PCB top.
wire_width = 12; // Wire exit only.
wire_height = 6;
wire_y = -2.5;
wire_above_pcb = 6.7; // Slot center above PCB top.

wall = 1.8;
floor = 1.8;
roof = 1.8;

$fn = 32;
eps = 0.02;
inner_x = pcb_width/2 + pcb_clearance;
inner_y = pcb_length/2 + pcb_length_clearance;
outer_x = inner_x + wall;
outer_y = inner_y + wall;
pin_space_below = header_tail_length + pin_clearance;
seat_z = floor + pin_space_below;
pcb_top = seat_z + pcb_thickness;
seam = pcb_top + 8.8;
lid_inside = pcb_top + headroom;
top_z = lid_inside + roof;

// Internal perimeter tongue and concealed snap latches.
tongue_t = 0.6; // Thin enough that the rim ring opening clears the PCB.
tongue_h = 6.3; // Above the seam.
ledge_h = 1.2; // Connects the tongue to the base wall below the seam.
tongue_ox = inner_x - tongue_gap;
tongue_ix = tongue_ox - tongue_t;
tongue_oy = inner_y - tongue_gap;
tongue_iy = tongue_oy - tongue_t;
tongue_chamfer = 4.0; // Corner cut on the ring so the corners cannot splay.

barb_p = 0.9;
barb_width = 6.5;
latch_width = 7.5;
slot_w = 0.6;
latch_ys = [-14, 14];
barb_low = seam + 4.4;
barb_high = barb_low + barb_p;
pocket_z0 = barb_low - pocket_clearance;
pocket_z1 = barb_high + pocket_clearance + 0.2;
pocket_h = pocket_z1 - pocket_z0;
pocket_depth = 1.0;
release_r = 1.0;

// Pry reliefs at the USB end; the lid sits flush on the base rim at the seam.
pry_width = 4;
pry_height = 1.8;
pry_depth = 1.0;
pry_xs = [-11.5, 11.5];

module rounded_box(hx, hy, r, z, h) {
    translate([0, 0, z]) linear_extrude(height = h)
        hull() for (x = [-hx+r, hx-r], y = [-hy+r, hy-r])
            translate([x, y]) circle(r = r);
}

module openings() {
    // Stadium profile matches the rounded USB-C plug shell.
    r = usb_height/2;
    translate([usb_x, -outer_y + wall + eps, pcb_top + usb_above_pcb])
        rotate([90, 0, 0])
            linear_extrude(height = wall + 2*eps)
                hull() for (x = [-usb_width/2+r, usb_width/2-r])
                    translate([x, 0]) circle(r = r);
    translate([tongue_ix-eps, wire_y - wire_width/2,
               pcb_top + wire_above_pcb - wire_height/2])
        cube([outer_x-tongue_ix+2*eps, wire_width, wire_height]);
}

module rim_tongue() {
    // Both ring halves keep the same faces, with the corners cut off so the
    // thin ring corners cannot splay and bind the lid.
    intersection() {
        union() {
            // Inward ledge joins the tongue to the base wall below the seam.
            difference() {
                rounded_box(inner_x, inner_y, 0.6, seam-ledge_h, ledge_h+eps);
                rounded_box(tongue_ix, tongue_iy, 0.6, seam-ledge_h-eps, ledge_h+2*eps);
            }
            difference() {
                rounded_box(tongue_ox, tongue_oy, 0.6, seam, tongue_h+eps);
                rounded_box(tongue_ix, tongue_iy, 0.6, seam-eps, tongue_h+2*eps);
            }
        }
        translate([0, 0, seam-ledge_h-eps])
            linear_extrude(height = ledge_h + tongue_h + 3*eps)
                polygon(octagon(inner_x + 1, inner_y + 1, tongue_chamfer));
    }
}

function octagon(hx, hy, c) = [
    [-hx + c, -hy], [hx - c, -hy], [hx, -hy + c], [hx, hy - c],
    [hx - c, hy], [-hx + c, hy], [-hx, hy - c], [-hx, -hy + c],
];

module barb_plus() {
    // Chamfered top cams the lid wall outward during descent.
    translate([0, barb_width/2, 0]) rotate([90, 0, 0])
        linear_extrude(height = barb_width)
            polygon([
                [tongue_ox, barb_low],
                [tongue_ox + barb_p, barb_low],
                [tongue_ox, barb_high],
            ]);
}

module latch_slots_plus() {
    for (dy = [-(latch_width/2 + slot_w/2), latch_width/2 + slot_w/2])
        translate([tongue_ix-0.1, dy - slot_w/2, seam-0.01])
            cube([tongue_t+0.2, slot_w, tongue_h+0.2]);
}

module lid_pocket_plus() {
    // Blind recess in the lid inner wall; the barb's flat underside catches here.
    translate([inner_x-0.1, -latch_width/2 - latch_clearance/2, pocket_z0])
        cube([pocket_depth+0.1, latch_width + latch_clearance, pocket_h]);
    translate([inner_x+pocket_depth-0.5, 0, (pocket_z0+pocket_z1)/2])
        rotate([0, 90, 0]) cylinder(h = wall+1.0, r = release_r);
}

module base() {
    difference() {
        union() {
            difference() {
                rounded_box(outer_x, outer_y, 2.4, 0, seam);
                rounded_box(inner_x, inner_y, 0.6, floor, seam-floor+eps);
            }
            // End shelves leave both solder-tail rows and the PCB center clear.
            for (side = [-1, 1], x = [-10.5, 10.5])
                translate([x-1.1, side*inner_y-1.5, floor-eps])
                    cube([2.2, 3, pin_space_below+eps]);
            rim_tongue();
            for (y = latch_ys) {
                translate([0, y, 0]) barb_plus();
                translate([0, y, 0]) scale([-1, 1, 1]) barb_plus();
            }
        }
        openings();
        for (x = pry_xs)
            translate([x - pry_width/2, -outer_y - eps, seam - pry_height])
                cube([pry_width, pry_depth + eps, pry_height + eps]);
        for (y = latch_ys) {
            translate([0, y, 0]) latch_slots_plus();
            translate([0, y, 0]) scale([-1, 1, 1]) latch_slots_plus();
        }
    }
}

module lid() {
    difference() {
        union() {
            difference() {
                rounded_box(outer_x, outer_y, 2.4, seam, top_z-seam+eps);
                rounded_box(inner_x, inner_y, 0.6, seam-eps, lid_inside-seam+eps);
                openings();
            }
        }
        for (y = latch_ys) {
            translate([0, y, 0]) lid_pocket_plus();
            translate([0, y, 0]) scale([-1, 1, 1]) lid_pocket_plus();
        }
    }
}

module lid_for_print() {
    translate([0, 0, top_z]) rotate([0, 180, 0]) lid();
}
