// Shared dimensions and geometry for a single-sensor breakout box and its lid.
include <box_lib.scad>

/* [Sensor cavity] */
sensor_ix = 22;          // [18:1:30]
sensor_iy = 16;          // [12:1:24]
sensor_ih = 14;          // [12:1:24]

module sensor_box() {
    difference() {
        breakout_box(sensor_ix, sensor_iy, sensor_ih);
        // Cable exit through the -X wall.
        translate([-sensor_ix/2 - wall - eps, 0, floor_t + 6])
            rotate([0, 90, 0])
                cylinder(d = 4.5, h = wall + 2*eps);
    }
}
