// CJMCU-811 — CCS811 eCO2/TVOC air quality breakout (6-pin board).
//
// Dimensions are the common black 6-pin CJMCU-811: PCB 21 x 15 x 1.6 mm.
// Pin count and order vary by batch (6-pin VCC GND SCL SDA WAK INT is assumed
// here; some batches add RST/ADD). Check your silkscreen before printing.
//
// Placement: ventilate directly over the silver metal lid near board centre.
// CO2/TVOC readings are meaningless if the sensor is in stale air, so the
// enclosure needs a real opening (not just a slotted seam) over this board.

/* [Variant] */
pins = true;

/* [Quality] */
$fn = 32;

pcb_w = 21.0;   // X
pcb_l = 15.0;   // Y, header on the -Y long edge
pcb_t = 1.6;

header_n = 6;
pitch = 2.54;
header_inset = 1.27;

// CCS811 LGA: 2.7 x 4.0 x 1.1 metal lid, near centre, away from the header.
lid_w = 2.7;
lid_l = 4.0;
lid_x = pcb_w / 2;
lid_y = 8.5;

module pin_header(n = 4) {
    for (i = [0 : n - 1]) {
        translate([i * pitch, 0, 0]) {
            // Insulator sits on the component face; the solder tail drops
            // through the PCB below it.
            color("gold")
                translate([-0.32, -0.32, -3.0])
                    cube([0.64, 0.64, 3.0 + 2.5 + 6.0]);
            color("dimgray")
                translate([-1.27, -1.27, 0])
                    cube([2.54, 2.54, 2.5]);
        }
    }
}

module ccs811_board(pins = true) {
    color("black")
        cube([pcb_w, pcb_l, pcb_t]);

    // Metal sensor lid with the small gas aperture on top.
    color("silver")
        translate([lid_x - lid_w / 2, lid_y - lid_l / 2, pcb_t])
            difference() {
                cube([lid_w, lid_l, 1.1]);
                translate([lid_w / 2, lid_l / 2, 0.55])
                    cylinder(d = 0.6, h = 3.0, center = true);
            }

    // Passives and the 3.3 V LDO beside the lid.
    color("dimgray")
        translate([4.0, 10.5, pcb_t])
            cube([2.9, 2.8, 1.0]);
    color("dimgray")
        translate([pcb_w - 7.0, 10.5, pcb_t])
            cube([2.9, 2.8, 1.0]);

    // Pin-1 marker.
    translate([pcb_w / 2 - 7.5, header_inset + 2.2, pcb_t])
        cylinder(d = 1.2, h = 0.2, $fn = 16);

    if (pins)
        translate([pcb_w / 2 - (header_n - 1) * pitch / 2, header_inset, pcb_t])
            pin_header(header_n);
}

ccs811_board(pins = pins);
