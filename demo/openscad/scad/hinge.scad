// Shared hinge geometry for the simulation demo.
module hinge_base() {
    difference() {
        cube([60, 40, 4]);
        translate([15, 20, -1]) cylinder(h = 6, d = 8);
    }
}

module hinge_arm(angle = 0) {
    translate([15, 20, 5])
        rotate([0, 0, angle])
            translate([-1.5, 0, 0])
                cube([3, 22, 3]);
}
