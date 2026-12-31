// Parametric perfboard generator for the LeafLab strip boards (2 x 8 cm class).
//
// The boards have a grid of unconnected plated through holes: six rows across
// the width, with a row of larger surface pads (no drill) along each long
// edge. Set the dimensions below to match the batch in hand and render this
// file directly for an STL.
//
// Placement: board lies on the XY plane, component/pad face up (+Z), origin
// at the board centre.

/* [Board] */
board_w = 20;          // Y, across the rows
board_l = 80;          // X, along the columns
board_t = 1.6;
corner_r = 1.0;

/* [Hole grid] */
pitch = 2.54;
hole_rows = 6;         // through-hole rows across the width
hole_cols = 28;        // through-hole columns
hole_d = 1.0;

/* [Surface pads] */
pad_rows = 2;          // one larger-pad row along each long edge, no drill
pad_d = 2.2;
pad_t = 0.1;           // copper thickness drawn on the pad face

/* [Detail] */
$fn = 32;

eps = 0.05;

module board_2d() {
    hull()
        for (x = [-board_l/2 + corner_r, board_l/2 - corner_r],
             y = [-board_w/2 + corner_r, board_w/2 - corner_r])
            translate([x, y]) circle(r = corner_r);
}

rows_total = hole_rows + pad_rows;
// All rows centred across the width; the pad rows are the outer edges.
pad_ys = [for (i = [0 : pad_rows - 1])
              ((i == 0 ? 0 : rows_total - 1) - (rows_total - 1)/2) * pitch];
hole_ys = [for (i = [pad_rows/2 : rows_total - 1 - pad_rows/2])
               (i - (rows_total - 1)/2) * pitch];
col_xs = [for (i = [0 : hole_cols - 1]) (i - (hole_cols - 1)/2) * pitch];

module perfboard() {
    union() {
        // Substrate with the drilled rows.
        color("seagreen")
            difference() {
                linear_extrude(height = board_t) board_2d();
                for (y = hole_ys, x = col_xs)
                    translate([x, y, -eps])
                        cylinder(d = hole_d, h = board_t + 2*eps);
            }
        // Large surface pads along both long edges, not drilled.
        color("gold")
            for (y = pad_ys, x = col_xs)
                translate([x, y, board_t])
                    cylinder(d = pad_d, h = pad_t);
    }
}

perfboard();
