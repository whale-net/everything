// Blanking lid for the mux-bay power-in slot. Print plug up.
include <ports.scad>

color("gainsboro")
    translate([0, 0, blank_t]) rotate([180, 0, 0])
        port_blank(power_w, power_h);
