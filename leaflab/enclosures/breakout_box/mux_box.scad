// Side enclosure for the TCA9548A I2C mux (HW-617, 31.5 x 21.4 x 1.6 mm).
// Main bus enters at -X, four channel cables leave at +X.
include <mux_dims.scad>

color("lightsteelblue")
    mux_box();
