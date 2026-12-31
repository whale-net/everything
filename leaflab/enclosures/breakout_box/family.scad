// Render layout: mux box, two sensor boxes, and their lids in exploded view.
include <box_lib.scad>
use <mux_box.scad>
use <sensor_box.scad>

color("lightsteelblue") translate([-36, 0, 0])
    mux_box();
color("gainsboro") translate([-36, 0, 44]) rotate([18, 0, 0])
    breakout_lid(36, 26, vents = false);

for (y = [-19, 19]) {
    color("lightsteelblue") translate([40, y, 0])
        sensor_box();
    color("gainsboro") translate([40, y, 36]) rotate([14, 0, 0])
        breakout_lid(22, 16, vents = true);
}
