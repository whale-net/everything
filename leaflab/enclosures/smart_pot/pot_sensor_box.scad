// Add-on sensor box for the SHT31-D and BH1750, with the TCA9548A mux holder
// merged under it. Slides onto a rim expansion rail from above; the sensor
// boards drop in through the top slots onto holder ledges, and the mux mounts
// on the bosses in the lower bay, whose side walls carry the cable ports.
include <mount.scad>
include <ports.scad>
include <sbox.scad>

sbox_clip_angle = 0;      // Use the same angle as a mount_angles entry

/* [Mux holder — TCA9548A HW-617, merged under the sensor box] */
bay_inner_w = 34;         // Y, clears the 21.4 mm board
bay_inner_h = 38;         // Z, clears the 31.5 mm board
bay_inner_depth = 20;     // X, clears the 6 mm header plus board
bay_wall = 2.4;
board_standoff = 4.0;     // Boss height behind the mux PCB
board_w = 21.4;           // TCA9548A PCB width (short edge)
board_h = 31.5;           // TCA9548A PCB length (long edge)
board_hole_inset = 4.5;   // M3 holes, diagonal corners
screw_d = 2.8;            // M3 self-tapping pilot

// The bay top merges into the sensor box bottom at z = 0; its back face sits
// just outside the rail stop shelf so the module can slide down freely.
bay_xb = mount_stop_t + 1;               // 7 mm outward from the crest
bay_ow = bay_inner_w + 2*bay_wall;
bay_oh = bay_inner_h + 2*bay_wall;
bay_x_board = bay_xb + bay_wall;         // cavity back face
bay_outer_x = bay_x_board + bay_inner_depth;
bay_zc = -bay_oh/2;                      // bay centre below the sensor box
port_x = bay_x_board + bay_inner_depth/2;

module bay_lower_shell() {
    // Bay block with a 45° underside chamfer so the module prints support-free.
    difference() {
        translate([bay_xb, -bay_ow/2, -bay_oh])
            cube([bay_outer_x - bay_xb, bay_ow, bay_oh]);
        translate([0, bay_ow/2, 0])
            rotate([90, 0, 0])
                linear_extrude(height = bay_ow)
                    polygon([[bay_xb, -bay_oh],
                             [bay_outer_x, -bay_oh],
                             [bay_outer_x, -bay_oh + (bay_outer_x - bay_xb)]]);
    }
}

module bay_bosses() {
    for (sy = [-1, 1], sz = [-1, 1])
        translate([bay_x_board,
                   sy * (board_w/2 - board_hole_inset),
                   bay_zc + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = 6.5, h = board_standoff);
}

module bay_lower_cavity() {
    translate([bay_x_board, -bay_inner_w/2, bay_zc - bay_inner_h/2])
        cube([bay_inner_depth + eps, bay_inner_w, bay_inner_h]);
}

module bay_side_slot(yside, xc, zc, w, h) {
    y = yside > 0 ? bay_inner_w/2 - 0.5
                  : -(bay_inner_w/2 + bay_wall) - 0.5;
    translate([xc - w/2, y, zc - h/2])
        cube([w, bay_wall + 1, h]);
}

module bay_slots() {
    // Cable slots on both walls, and one larger power-in slot on the -Y wall.
    for (ys = [-1, 1], zs = [-1, 1])
        bay_side_slot(ys, port_x,
                      bay_zc + zs * (bay_inner_h/2 - port_h/2 - 2.5),
                      port_w, port_h);
    bay_side_slot(-1, port_x, bay_zc, power_w, power_h);
}

module bay_screw_holes() {
    for (sy = [-1, 1], sz = [-1, 1])
        translate([bay_xb + 0.5,
                   sy * (board_w/2 - board_hole_inset),
                   bay_zc + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = screw_d, h = 6 + eps);
}

module link_holes() {
    // Sensor and soil leads drop from the sensor cavity floor into the bay.
    x = sbox_cav0 + 6;
    for (y = [sbox_sht_y, sbox_light_y])
        translate([x, y, -bay_wall - 1])
            cylinder(d = 4.5, h = sbox_floor + bay_wall + 2);
    translate([x, -1, -bay_wall - 1])
        cylinder(d = 6, h = sbox_floor + bay_wall + 2);
}

module sensor_box(angle = sbox_clip_angle) {
    a = angle;
    r = r_crest(mount_z0);
    vx = r * cos(a);
    vy = r * sin(a);
    mount_at(a)
        color("lightsteelblue")
        difference() {
            union() {
                difference() {
                    union() {
                        translate([-10, -sbox_ow/2, 0])
                            cube([sbox_front + 10, sbox_ow, sbox_h]);
                        bay_lower_shell();
                    }
                    sbox_cavity();
                    sbox_board_slots();
                    bay_lower_cavity();
                    bay_slots();
                }
                sbox_holders();
                bay_bosses();
            }
            // Mate to the fluted shell with 0.3 mm print clearance.
            rotate([0, 0, -a])
                translate([-vx, -vy, -mount_z0])
                    pot_outer_solid(0.3);
            // Slide-on dovetail channel, open top and bottom.
            mount_socket_cut(sbox_h);
            bay_screw_holes();
            link_holes();
        }
}

// Standalone render; scenario files set SMART_SENSOR_BOX_SCENARIO before including.
if (is_undef(SMART_SENSOR_BOX_SCENARIO)) sensor_box();
