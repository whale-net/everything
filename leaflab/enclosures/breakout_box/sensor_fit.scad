// Fit check for the sensor box and lid at the given cavity dimensions.
//
// Every piece of the top-level union must render empty.
include <sensor_dims.scad>

$fn = 32;

top = floor_t + sensor_ih;

// A plug grown past the designed clearance must be wider than the cavity, so
// the body wall checks below cannot pass with an oversized cavity.
grown = fit_clearance + 0.05;
assert((sensor_ix - 2*fit_clearance) + 2*grown > sensor_ix,
       "sensor lid plug is not tighter than its cavity");
assert((sensor_iy - 2*fit_clearance) + 2*grown > sensor_iy,
       "sensor lid plug is not tighter than its cavity");

module board_gauge() {
    // Largest supported breakout board: BH1750 GY-302, 13.9 x 10.5 mm.
    translate([-13.9/2, -10.5/2, floor_t + 0.02])
        cube([13.9, 10.5, 1.6]);
}

module lid_seated_plug() {
    translate([0, 0, top])
        intersection() {
            breakout_lid(sensor_ix, sensor_iy, vents = true);
            translate([-100, -100, -plug_h - 1])
                cube([200, 200, plug_h + 1 - 0.01]);
        }
}

module expected_void() {
    translate([0, 0, floor_t + 0.02])
        linear_extrude(height = sensor_ih - 0.04)
            rrect(sensor_ix - 0.04, sensor_iy - 0.04, 0.98);
}

module expected_wall_band() {
    difference() {
        translate([0, 0, floor_t + 0.01])
            linear_extrude(height = sensor_ih - 0.02)
                rrect(sensor_ix + 0.8, sensor_iy + 0.8, 1.4);
        translate([0, 0, floor_t - 0.5])
            linear_extrude(height = sensor_ih + 1)
                rrect(sensor_ix, sensor_iy, 1);
        // Cable exit through the -X wall.
        translate([-sensor_ix/2 - wall - eps - 0.1, 0, floor_t + 6])
            rotate([0, 90, 0])
                cylinder(d = 4.6, h = wall + 2*eps + 0.3);
    }
}

union() {
    intersection() { sensor_box(); lid_seated_plug(); }
    intersection() { sensor_box(); board_gauge(); }
    intersection() { sensor_box(); expected_void(); }
    difference() { expected_wall_band(); sensor_box(); }
}
