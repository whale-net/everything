// Small breakout enclosure for one I2C sensor board (SHT31-D, BH1750, …).
// One cable exit at -X; the vented lid lets air and light reach the sensor.
include <sensor_dims.scad>

color("lightsteelblue")
    sensor_box();
