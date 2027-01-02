// Fused bottom sensor box: shared dimensions for the pot shell and its
// friction-fit lid. Local frame: +X outward from the pot, +Y tangent, +Z up
// from the pot base. All dimensions are millimetres.
//
// The box sits low on the shell so the sensors stay near the soil, and the
// boards drop in from the top: each one slides down a slot in the top wall
// until it rests on the holder ledge inside the cavity.

/* [Fused sensor box] */
sbox_angle = 90;          // Sits between the two rim mounts, on the bay's +Y side
sbox_wall = 2.4;
sbox_floor = 2.4;
sbox_inner_w = 34;        // Tangent width of the sensor cavity
sbox_nook_h = 13;         // Cavity height above the floor
sbox_depth = 12;          // Cavity depth from the pot wall to the opening
sbox_fit = 0.3;
sbox_plug_h = 2.4;
sbox_lid_t = 2.4;

/* [Sensor boards and drop-in slots] */
sht31_w = 12;             // SHT31-D board width (tangent)
sht31_h = 10;             // SHT31-D board height
bh1750_w = 13.9;          // BH1750 board width (tangent)
bh1750_h = 10.5;          // BH1750 board height
sbox_pcb_t = 1.6;         // PCB thickness
sbox_slot_clr = 0.4;      // Clearance around the board in its slot
sbox_hold_h = 2.0;        // Holder ledge height above the cavity floor
sbox_sht_y = -10;         // Board centres along Y
sbox_light_y = 8;

sbox_eps = 0.05;
sbox_ow = sbox_inner_w + 2*sbox_wall;
sbox_h = sbox_floor + sbox_nook_h + sbox_wall;
// Opening plane sits just outside the shell crest at the box top.
sbox_cav0 = 0.5;
sbox_front = sbox_cav0 + sbox_depth;
// Boards slide down at this depth inside the cavity.
sbox_board_x = sbox_cav0 + sbox_depth*0.55;
sbox_cable_x = sbox_cav0 + 1.2;

module sbox_solid() {
    // Solid block fused into the shell; the cavity is cut by the pot.
    translate([-30, -sbox_ow/2, 0])
        cube([sbox_front + 30, sbox_ow, sbox_h]);
}

module sbox_cavity() {
    // Sensor cavity, open outward for the friction-fit lid.
    translate([sbox_cav0, -sbox_inner_w/2, sbox_floor])
        cube([sbox_depth + sbox_eps, sbox_inner_w, sbox_nook_h]);
}

module sbox_board_slots() {
    // Narrow drop-in slots through the top wall, one per sensor board. The
    // board slides down from above and comes to rest on its holder ledge.
    for (b = [[sbox_sht_y, sht31_w], [sbox_light_y, bh1750_w]])
        translate([sbox_board_x - sbox_pcb_t/2 - sbox_slot_clr,
                   b[0] - b[1]/2 - sbox_slot_clr,
                   sbox_floor + sbox_nook_h - sbox_eps])
            cube([sbox_pcb_t + 2*sbox_slot_clr,
                  b[1] + 2*sbox_slot_clr,
                  sbox_wall + 2*sbox_eps]);
}

module sbox_holders() {
    // Ledges under each board that stop it at the right depth.
    for (b = [[sbox_sht_y, sht31_w], [sbox_light_y, bh1750_w]])
        translate([sbox_cav0, b[0] - b[1]/2, sbox_floor])
            cube([sbox_board_x + 2 - sbox_cav0, b[1], sbox_hold_h]);
}

module sbox_body() {
    // The cavity and the top slots are cut before the holders are added back.
    difference() {
        sbox_solid();
        sbox_cavity();
        sbox_board_slots();
    }
    sbox_holders();
}

module sbox_cable_exits() {
    // Leads exit near the back of the top wall and run up to the mux bay.
    for (y = [sbox_sht_y, sbox_light_y])
        translate([sbox_cable_x, y, sbox_floor + sbox_nook_h - 1])
            cylinder(d = 4.5, h = sbox_wall + 2);
    translate([sbox_cable_x, -1, sbox_floor + sbox_nook_h - 1])
        cylinder(d = 6, h = sbox_wall + 2);
}

module sbox_lid() {
    // Friction-fit lid: plate at z >= 0, plug at z < 0 pointing into the box.
    // Local X is the vertical (opening height) axis, local Y the tangent width.
    difference() {
        union() {
            linear_extrude(height = sbox_lid_t)
                square([sbox_h, sbox_ow], center = true);
            translate([0, 0, -sbox_plug_h])
                linear_extrude(height = sbox_plug_h + sbox_eps)
                    square([sbox_nook_h - 2*sbox_fit,
                            sbox_inner_w - 2*sbox_fit], center = true);
        }
        // Vent slots so air and light reach the SHT31-D and BH1750.
        for (i = [-1, 0, 1])
            translate([i * 4 - 1, -(sbox_inner_w - 10)/2,
                       -sbox_plug_h - sbox_eps])
                cube([2, sbox_inner_w - 10,
                      sbox_plug_h + sbox_lid_t + 2*sbox_eps]);
    }
}
