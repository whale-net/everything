// Friction-fit lid for the mux bay, plug up for printing.
include <hub_lib.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        breakout_lid(mux_ix, mux_iy, vents = false);
