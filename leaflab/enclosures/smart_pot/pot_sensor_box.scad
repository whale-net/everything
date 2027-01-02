// Add-on sensor box for the SHT31-D and BH1750. Slides onto a rim mount rail
// (expansion tab) from above, and the boards drop in through the top slots to
// rest on their holder ledges. Print upright, then press on the lid.
include <mount.scad>
include <sbox.scad>

sbox_clip_angle = 0;      // Use the same angle as a mount_angles entry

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
                    translate([-10, -sbox_ow/2, 0])
                        cube([sbox_front + 10, sbox_ow, sbox_h]);
                    sbox_cavity();
                    sbox_board_slots();
                    sbox_cable_exits();
                }
                sbox_holders();
            }
            // Mate to the fluted shell with 0.3 mm print clearance.
            rotate([0, 0, -a])
                translate([-vx, -vy, -mount_z0])
                    pot_outer_solid(0.3);
            // Slide-on dovetail channel, open top and bottom.
            mount_socket_cut(sbox_h);
        }
}

// Standalone render; scenario files set SMART_SENSOR_BOX_SCENARIO before including.
if (is_undef(SMART_SENSOR_BOX_SCENARIO)) sensor_box();
