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

module usb_plug_gauge() {
    // USB-C plug shell seated in the board receptacle and passing the wall
    // opening; the receptacle centre sits 1.65 mm over the PCB top.
    r = 2.5/2;
    translate([usb_x, -outer_y-12, pcb_top+usb_above_pcb])
        rotate([-90, 0, 0])
            linear_extrude(height = outer_y + 12 - pcb_length/2 + 8)
                hull() for (x = [-8.3/2+r, 8.3/2-r])
                    translate([x, 0]) circle(r = r);
}

module plug_gauges() {
    r = 5.5/2;
    translate([usb_x, -outer_y-1, pcb_top+usb_above_pcb])
        rotate([-90, 0, 0])
            linear_extrude(height = wall+2)
                hull() for (x = [-6+r, 6-r])
                    translate([x, 0]) circle(r = r);
    translate([inner_x-1, wire_y-5.5, pcb_top+wire_above_pcb-2.5])
        cube([wall+2, 11, 5]);
}

if (check == "shells") {
    intersection() {
        base();
        lid();
        // The two rim faces are allowed to touch at the seam.
        translate([-outer_x-5, -outer_y-1, 0])
            cube([2*outer_x+10, 2*outer_y+2, seam-eps]);
    }
} else if (check == "latch") {
    intersection() {
        base();
        lid();
        translate([-outer_x-5, -outer_y-1, seam+eps])
            cube([2*outer_x+10, 2*outer_y+2, top_z-seam]);
    }
} else if (check == "pcb") {
    intersection() { assembled(); pcb_gauge(); }
} else if (check == "ports") {
    intersection() { assembled(); plug_gauges(); }
} else if (check == "usb_plug") {
    intersection() { assembled(); usb_plug_gauge(); }
} else {
    assert(false, str("Unknown fit check: ", check));
}
