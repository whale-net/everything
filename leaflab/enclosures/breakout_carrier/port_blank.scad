// Blanking lid for an unused cable port, plug up for printing.
include <carrier_lib.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        port_blank();
