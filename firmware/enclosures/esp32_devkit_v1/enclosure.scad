// Millimeters. Component side up, USB at -Y, wire exit at +X.
pcb_width = 28.5;
pcb_length = 51.5;
pcb_thickness = 1.6;
pcb_clearance = 0.4; // Per edge.
pin_space_below = 4.8;
headroom = 17.2; // From PCB top to lid underside.

usb_width = 17; // Clear the cable overmold, not just the metal plug.
usb_height = 9;
usb_x = 0;
usb_above_pcb = 1.65; // Port center above PCB top.
wire_width = 25;
wire_height = 8.4;
wire_y = -2.5;
wire_above_pcb = 6.7; // Slot center above PCB top.

wall = 1.8;
floor = 1.8;
roof = 1.8;
clip_clearance = 0.55; // Air gap between the snap arms and the side walls.
clip_bite = 0.7;
clip_width = 8;
clip_thickness = 1.4;

$fn = 32;
eps = 0.02;
inner_x = pcb_width/2 + pcb_clearance;
inner_y = pcb_length/2 + pcb_clearance;
outer_x = inner_x + wall;
outer_y = inner_y + wall;
seat_z = floor + pin_space_below;
pcb_top = seat_z + pcb_thickness;
seam = pcb_top + 5.2;
lid_inside = pcb_top + headroom;
top_z = lid_inside + roof;
beam_x = outer_x + clip_clearance;
catch_z = seam - 4.1;
clip_tip_z = catch_z - 2.6;
snap_ramp = clip_bite + clip_clearance;
keepers_x = [-10.5, 10.5];

function clip_y(side) = side > 0 ? inner_y - 7 : -inner_y + 7;

module rounded_box(hx, hy, r, z, h) {
    translate([0, 0, z]) linear_extrude(height = h)
        hull() for (x = [-hx+r, hx-r], y = [-hy+r, hy-r])
            translate([x, y]) circle(r = r);
}

module openings() {
    translate([usb_x - usb_width/2, -outer_y-eps,
               pcb_top + usb_above_pcb - usb_height/2])
        cube([usb_width, wall+2*eps, usb_height]);
    translate([inner_x-eps, wire_y - wire_width/2,
               pcb_top + wire_above_pcb - wire_height/2])
        cube([wall+2*eps, wire_width, wire_height]);
}

module base() {
    difference() {
        union() {
            difference() {
                rounded_box(outer_x, outer_y, 2.4, 0, seam);
                rounded_box(inner_x, inner_y, 0.6, floor, seam-floor+eps);
            }
            // End shelves leave both solder-tail rows and the PCB center clear.
            for (side = [-1, 1], x = keepers_x)
                translate([x-1.1, side*inner_y-1.5, floor-eps])
                    cube([2.2, 3, pin_space_below+eps]);
        }
        openings();
        for (side = [-1, 1]) scale([side, 1, 1])
            latch_pocket(clip_y(side));
    }
}

module latch_pocket(y) {
    // Slope the pocket ceiling so the back wall can support the lip.
    depth = clip_bite + 0.3;
    bottom = catch_z-snap_ramp-0.35;
    ceiling = catch_z+0.35;
    translate([outer_x, y+clip_width/2+0.45, 0]) rotate([90, 0, 0])
        linear_extrude(height = clip_width+0.9)
            polygon([[-depth, bottom], [eps, bottom],
                     [eps, ceiling+depth+eps], [-depth, ceiling]]);
}

module latch(y) {
    // The ramp cams out over the tray; the flat ledge catches in its pocket.
    translate([0, y+clip_width/2, 0]) rotate([90, 0, 0])
        linear_extrude(height = clip_width)
            polygon([
                [beam_x, clip_tip_z],
                [beam_x+clip_thickness, clip_tip_z],
                [beam_x+clip_thickness, top_z+eps],
                [outer_x-0.7, top_z+eps],
                [outer_x-0.7, lid_inside],
                [beam_x, lid_inside-clip_clearance-0.7],
                [beam_x, catch_z+0.8],
                [beam_x-0.8, catch_z],
                [outer_x-clip_bite, catch_z],
                [beam_x, catch_z-snap_ramp],
            ]);
}

module pcb_keeper(x) {
    // Ramp inward below the seam, stopping just over the bare PCB edge.
    translate([x-1.1, -inner_y, 0]) rotate([90, 0, 90])
        linear_extrude(height = 2.2)
            polygon([
                [-0.2, seam+3.5], [1.85, seam+1.45],
                [1.85, pcb_top+0.35], [0.3, pcb_top+0.35],
                [0.3, seam-0.2], [-0.2, seam+0.3],
            ]);
}

module lid() {
    difference() {
        union() {
            difference() {
                rounded_box(outer_x, outer_y, 2.4, seam, top_z-seam+eps);
                rounded_box(inner_x, inner_y, 0.6, seam-eps, lid_inside-seam+eps);
                openings();
            }
            for (side = [-1, 1]) scale([side, 1, 1])
                latch(clip_y(side));
            for (x = keepers_x) {
                pcb_keeper(x);
                mirror([0, 1, 0]) pcb_keeper(x);
            }
        }
        // Trim the roof and clip roots to one common print-bed plane.
        reach = outer_x+clip_clearance+clip_thickness+1;
        translate([-reach, -outer_y-1, top_z])
            cube([2*reach, 2*outer_y+2, 1]);
    }
}

module lid_for_print() {
    translate([0, 0, top_z]) rotate([0, 180, 0]) lid();
}
