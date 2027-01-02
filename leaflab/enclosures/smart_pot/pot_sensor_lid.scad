// Vented friction-fit lid for the smart pot's fused bottom sensor box.
// Print flat, plate down, plug up.
include <sbox.scad>

color("gainsboro")
    translate([0, 0, sbox_lid_t]) rotate([180, 0, 0])
        sbox_lid();
