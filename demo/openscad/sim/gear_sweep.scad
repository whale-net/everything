angle = 0;

module gear() {
    cylinder(h = 4, r = 14, center = true);
    for (a = [0:30:330]) {
        rotate([0, 0, a]) translate([16, 0, 0]) cube([4, 4, 4], center = true);
    }
}

module housing() {
    difference() {
        cube([50, 50, 6], center = true);
        cylinder(h = 8, r = 20, center = true);
    }
}

// The toothed wheel must have clearance to rotate inside the housing.
intersection() {
    housing();
    rotate([0, 0, angle]) gear();
}
