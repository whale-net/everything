// Friction-fit lid for the breakout carrier, plug up for printing.
include <carrier_lib.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        carrier_lid_shape();
