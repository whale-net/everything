// Shared dimensions for the TCA9548A mux bay and its lid.
//
// Length runs along the board's long edge; width along its short edge.
include <box_lib.scad>

/* [Mux board] */
mux_board_l = 31.5;
mux_board_w = 21.4;

/* [Mux cavity] */
mux_clearance_l = 4.5;
mux_clearance_w = 4.6;
mux_ix = mux_board_l + mux_clearance_l;
mux_iy = mux_board_w + mux_clearance_w;
