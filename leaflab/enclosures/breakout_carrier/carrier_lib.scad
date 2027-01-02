// Dimensions and geometry for the perfboard breakout carrier.
//
// A 2 x 8 cm perfboard rides on four posts with four 5.08 mm screw blocks
// soldered on it: two along the +Y hole row and two along the -Y hole row,
// all sixteen pins landing on perfboard holes. Each block lines up with a
// wall port, so a sensor cable clamps at the block, crosses the bend gap and
// leaves through the port. Unused ports take the friction-fit blank. The ESP32
// lead enters through the Ø6 hole in the -X wall and solders into the four
// bus holes at the left end of the board.
include <../breakout_box/box_lib.scad>

// Board dimensions and the hole grid live in perfboard.scad.
perfboard_embedded = true;
include <perfboard.scad>

/* [Quality] */
$fn = 64;

/* [Terminal blocks] KF301 4-way, 5.08 mm */
tb_pitch = 5.08;
tb_poles = 4;
tb_len = 20.6;
tb_depth = 10.0;
tb_height = 10.2;

/* [Enclosure] */
inner_x = board_l + 12;
inner_y = board_w + 20;
inner_h = 22;
seat_z = floor_t + 4.0;            // board underside above the floor

/* [Ports and blanks] */
port_w = 18;
port_h = 8;
port_blank_w = 19.5;
port_blank_h = 14;
in_hole_d = 6;
in_hole_y = 0;

/* [Derived layout] */
post = 5;
// Posts stand just outboard of the last drilled column, under the surface pads,
// so every solder joint hangs free.
post_x = max(hole_xs) + 1.2 + post/2;
post_y = board_w/2 - 5;
corner_clr = 0.4;
block_cxs = [-21.59, 21.59];       // two blocks per long edge
block_sides = [-1, 1];             // -Y and +Y block rows
block_pin_y = 6.35;                // +Y-most (and -Y-most) hole row
block_z = seat_z + board_t;        // block base = perfboard top
wire_z = block_z + 4.5;            // wire entry height
roof_z = floor_t + inner_h;        // wall top / lid seat
outer_x = inner_x + 2*wall;
outer_y = inner_y + 2*wall;

function block_pole_x(cx, i) = cx + (i - (tb_poles - 1)/2) * tb_pitch;
function block_body_y0(sy) = sy * (block_pin_y - tb_depth/2);
function block_wire_y(sy) = sy * (block_pin_y + tb_depth/2);
// Four free middle hole rows carry the V, GND, SDA and SCL bus rails.
bus_rows = [3.81, 1.27, -1.27, -3.81];
function bus_y(k) = bus_rows[k];

module carrier_body() {
    union() {
        difference() {
            // Rounded outer shell.
            linear_extrude(height = roof_z) rrect(outer_x, outer_y, corner_r);
            // Inner cavity.
            translate([0, 0, floor_t])
                linear_extrude(height = inner_h + eps)
                    rrect(inner_x, inner_y, 1);
            // One cable port per block through both long walls.
            for (sy = block_sides, cx = block_cxs)
                translate([cx - port_w/2,
                           sy > 0 ? inner_y/2 - 1 : -inner_y/2 - wall - 1,
                           wire_z - port_h/2])
                    cube([port_w, wall + 2, port_h]);
            // ESP32 lead entry through the -X wall, centred on the board.
            translate([-outer_x/2 - eps, in_hole_y, wire_z])
                rotate([0, 90, 0]) cylinder(d = in_hole_d, h = wall + 2*eps);
        }
        // Support posts under the board's free half.
        for (sx = [-1, 1], sy = [-1, 1])
            translate([sx * post_x - post/2, sy * post_y - post/2, 0])
                cube([post, post, seat_z]);
        // Corner guides capturing all four board corners.
        for (sx = [-1, 1], sy = [-1, 1]) {
            x0 = sx > 0 ? board_l/2 + corner_clr
                        : -(board_l/2 + corner_clr + post);
            y0 = sy > 0 ? board_w/2 + corner_clr
                        : -(board_w/2 + corner_clr + post);
            translate([x0, y0, 0])
                cube([post, post, seat_z + board_t + 1.4]);
        }
        // Mounting ears on both ends, flush with the floor.
        translate([outer_x/2, 0, 0]) mount_tab();
        translate([-outer_x/2, 0, 0]) scale([-1, 1, 1]) mount_tab();
    }
}

module carrier_lid_shape() {
    breakout_lid(inner_x, inner_y, vents = false);
}

module port_blank() {
    // Friction-fit blank for one wall port. Local origin at the port centre:
    // plate at z >= 0, plug at z < 0 (points into the wall).
    union() {
        linear_extrude(height = lid_t) rrect(port_blank_w, port_blank_h, 2);
        translate([0, 0, -plug_h])
            linear_extrude(height = plug_h)
                rrect(port_w - 2*fit_clearance, port_h - 2*fit_clearance, 0.5);
    }
}
