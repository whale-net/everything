// Add-on sensor box for the SHT31-D and BH1750. Slides onto a rim mount rail
// (expansion tab) from above, and the boards drop in through the top slots to
// rest on their holder ledges. Print upright, then press on the lid.
include <mount.scad>
include <sbox.scad>

sbox_clip_angle = 0;      // Use the same angle as a mount_angles entry
sbox_shell_gap = 0.3;     // Clearance to the fluted shell

module sensor_box_part(angle = sbox_clip_angle) {
    // Print orientation, flat on its floor, in the mount_at frame.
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
        // Mate to the fluted shell, seated and while sliding on from the rim.
        for (up = [0, liner_h - mount_z0])
            translate([0, 0, -up])
                pot_in_mount_frame(angle)
                    pot_outer_solid(sbox_shell_gap, liner_h + 2*sbox_h);
        // Slide-on dovetail channel, open top and bottom.
        mount_socket_cut(sbox_h);
    }
}

module sensor_box(angle = sbox_clip_angle) {
    // Seated on the rail at `angle`, parallel to the pot wall.
    mount_at(angle) sensor_box_part(angle);
}

// Standalone render; scenario files set SMART_SENSOR_BOX_SCENARIO before including.
if (is_undef(SMART_SENSOR_BOX_SCENARIO)) sensor_box_part();
