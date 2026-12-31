// Small breakout enclosure for one I2C sensor board (SHT31-D, BH1750, …).
// One cable exit at -X; the vented lid lets air and light reach the sensor.
include <box_lib.scad>

sensor_ix = 22;
sensor_iy = 16;
sensor_ih = 14;

module sensor_box() {
    difference() {
        breakout_box(sensor_ix, sensor_iy, sensor_ih);
        translate([-sensor_ix/2 - wall - eps, 0, floor_t + 6])
            rotate([0, 90, 0])
                cylinder(d = 4.5, h = wall + 2*eps);
    }
}

color("lightsteelblue")
    sensor_box();
