// Vented friction-fit lid for a sensor breakout box, plug up for printing.
include <sensor_dims.scad>

color("gainsboro")
    translate([0, 0, lid_t]) rotate([180, 0, 0])
        breakout_lid(sensor_ix, sensor_iy, vents = true);
