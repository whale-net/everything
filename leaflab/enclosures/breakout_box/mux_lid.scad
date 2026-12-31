// Friction-fit lid for the mux box.
use <box_lib.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        breakout_lid(36, 26, vents = false);
