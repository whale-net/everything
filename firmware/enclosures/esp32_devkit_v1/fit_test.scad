include <enclosure.scad>

check = "shells";

module assembled() {
    base();
    lid();
}

module pcb_gauge() {
    // Leave intended seating contact out of the interference check.
    translate([-pcb_width/2, -pcb_length/2, seat_z+eps])
        cube([pcb_width, pcb_length, pcb_thickness]);
    for (x = [-12.7, 12.7])
        translate([x-1.3, -20, seat_z-4.4])
            cube([2.6, 40, 10.4]);
}

module plug_gauges() {
    translate([usb_x-8, -outer_y-1, pcb_top+usb_above_pcb-4])
        cube([16, wall+2, 8]);
    translate([inner_x-1, wire_y-11.5, pcb_top+wire_above_pcb-3.5])
        cube([wall+2, 23, 7]);
}

if (check == "shells") {
    intersection() {
        base();
        lid();
        // The two rim faces are allowed to touch at the seam.
        translate([-outer_x-5, -outer_y-1, 0])
            cube([2*outer_x+10, 2*outer_y+2, seam-eps]);
    }
} else if (check == "pcb") {
    intersection() { assembled(); pcb_gauge(); }
} else if (check == "ports") {
    intersection() { assembled(); plug_gauges(); }
} else {
    assert(false, str("Unknown fit check: ", check));
}
