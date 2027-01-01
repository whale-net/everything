// Parametric perfboard generator for the LeafLab strip boards (2 x 8 cm class).
//
// The boards are always six through-hole rows wide, with a column of larger
// surface pads (no drill) at each short end. The holes are unconnected plated
// through holes. Set the dimensions below to match the batch in hand and
// render this file directly for an STL.
//
// Placement: board lies on the XY plane, component/pad face up (+Z), origin
// at the board centre.

/* [Board] */
board_w = 20;          // [16:0.5:30] Y, across the six hole rows
board_l = 80;          // [73.5:0.5:100] X, along the columns
board_t = 1.6;
board_corner_r = 1.0;

/* [Hole grid] */
pitch = 2.54;
hole_rows = 6;         // always six rows across the width
hole_d = 1.0;

/* [Surface pads] */
pad_cols = 2;          // one pad column at each short end, no drill
pad_d = 2.2;
pad_t = 0.1;           // copper thickness drawn on the pad face
pad_margin = 5.0;      // about the board end to the outermost column centre

/* [Detail] */
$fn = 32;

eps = 0.05;

// Even column count so the carrier's blocks at x = +/-21.59 stay on holes.
total_cols = 2 * floor((board_l/2 - pad_margin) / pitch + 0.5 + 1e-6);
hole_cols = total_cols - pad_cols;
col_xs = [for (c = [0 : total_cols - 1]) (c - (total_cols - 1)/2) * pitch];
pad_xs = [for (c = [0 : total_cols - 1]) if (c < pad_cols/2 || c > total_cols - 1 - pad_cols/2) col_xs[c]];
hole_xs = [for (c = [0 : total_cols - 1]) if (c >= pad_cols/2 && c <= total_cols - 1 - pad_cols/2) col_xs[c]];
hole_ys = [for (r = [0 : hole_rows - 1]) (r - (hole_rows - 1)/2) * pitch];

module board_2d() {
    hull()
        for (x = [-board_l/2 + board_corner_r, board_l/2 - board_corner_r],
             y = [-board_w/2 + board_corner_r, board_w/2 - board_corner_r])
            translate([x, y]) circle(r = board_corner_r);
}

module perfboard() {
    union() {
        // Substrate with the drilled grid.
        color("seagreen")
            difference() {
                linear_extrude(height = board_t) board_2d();
                for (x = hole_xs, y = hole_ys)
                    translate([x, y, -eps])
                        cylinder(d = hole_d, h = board_t + 2*eps);
            }
        // Larger surface pads along both short ends, not drilled.
        color("gold")
            for (x = pad_xs, y = hole_ys)
                translate([x, y, board_t])
                    cylinder(d = pad_d, h = pad_t);
    }
}

// Skip the standalone render when the carrier includes this file as a library.
if (is_undef(perfboard_embedded))
    perfboard();
