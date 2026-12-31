// Vented friction-fit lid for a sensor breakout box.
use <box_lib.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        breakout_lid(22, 16, vents = true);
