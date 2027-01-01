// Friction-fit lid for the mux box, plug up for printing.
include <mux_dims.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        breakout_lid(mux_ix, mux_iy, vents = false);
