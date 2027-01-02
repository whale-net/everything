// Blanking lid for an unused mux-bay cable slot. Print plug up.
include <ports.scad>

color("gainsboro")
    translate([0, 0, blank_t]) rotate([180, 0, 0])
        port_blank(port_w, port_h);
