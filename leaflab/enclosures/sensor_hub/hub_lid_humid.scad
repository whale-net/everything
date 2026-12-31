// Louvered lid for the SHT31-D pod, plug up for printing.
include <hub_lib.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        hum_lid();
