// Mux bay side ports: slot sizes and the friction-fit blanks that close them.
// All dimensions are millimetres.

port_w = 10;              // Cable slot width along the bay depth
port_h = 8;               // Cable slot height
power_w = 12;             // One larger power-in slot
power_h = 10;

blank_t = 2.4;
blank_clearance = 0.3;
blank_plate_margin = 2.5;

module port_blank(w, h) {
    // Friction-fit blank for one slot: plate at z >= 0, plug at z < 0.
    union() {
        linear_extrude(height = blank_t)
            square([w + 2*blank_plate_margin, h + 2*blank_plate_margin],
                   center = true);
        translate([0, 0, -blank_t])
            linear_extrude(height = blank_t + 0.05)
                square([w - 2*blank_clearance, h - 2*blank_clearance],
                       center = true);
    }
}
