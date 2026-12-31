// Windowed lid for the BH1750 pod, plug up for printing.
include <hub_lib.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        light_lid();
