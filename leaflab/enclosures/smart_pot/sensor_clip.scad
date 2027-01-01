// Clip-on housing for the two local sensors (SHT31-D and BH1750) and the
// soil-probe / sensor cable exits. It mates to the fluted pot shell with a
// 0.3 mm clearance cut and slides down onto the shared dovetail rail from
// mount.scad. Print the pot, then print this clip, load the sensors, and slide
// it onto either rail above the mux bay.
include <mount.scad>

/* [Clip] */
clip_angle = 0;           // Use the same angle as a mount_angles entry
clip_w = 54;
clip_h = 22;
clip_x_back = -12;
clip_x_front = 18;

// Cavity layout, in the clip's local frame (X outward, Y across, Z up).
sht_y0 = -21;
sht_y1 = -7;
sht_z0 = 4.5;
sht_z1 = 16.5;
sht_x0 = 7;

light_y0 = 5;
light_y1 = 22;
light_z0 = 4.0;
light_z1 = 17.0;
light_x0 = 8;

/* [Quality] */
$fn = 96;

module sensor_clip(angle = clip_angle) {
    a = angle;
    r = r_crest(mount_z0);
    vx = r * cos(a);
    vy = r * sin(a);

    mount_at(a)
        color("lightsteelblue")
        difference() {
            union() {
                // Main body: solid block, split into sensor nooks below.
                translate([clip_x_back, -clip_w/2, 0])
                    cube([clip_x_front - clip_x_back, clip_w, clip_h]);
                // Small brow over both nooks.
                translate([clip_x_front, -clip_w/2, 18])
                    cube([3, clip_w, 4]);
            }
            // Mate to the pot shell's fluted profile with print clearance.
            rotate([0, 0, -a])
                translate([-vx, -vy, -mount_z0])
                    pot_outer_solid(0.3);
            // Shared slide-on dovetail channel, open top and bottom.
            mount_socket_cut(clip_h);
            // SHT31-D nook, open outward.
            translate([sht_x0, sht_y0, sht_z0])
                cube([clip_x_front - sht_x0 + eps, sht_y1 - sht_y0,
                      sht_z1 - sht_z0]);
            // BH1750 nook, open outward.
            translate([light_x0, light_y0, light_z0])
                cube([clip_x_front - light_x0 + eps, light_y1 - light_y0,
                      light_z1 - light_z0]);
            // Floor drain slots.
            for (y = [-17.5, -10.5])
                translate([10, y, -1]) cube([5, 1.6, 6.5]);
            for (y = [10.5, 16.5])
                translate([10, y, -1]) cube([5, 1.6, 6]);
            // Floor cable exits: one per sensor nook, plus the soil probe.
            translate([13, -14, -1]) cylinder(d = 4.5, h = 6.5);
            translate([13, 13.5, -1]) cylinder(d = 4.5, h = 6.5);
            translate([13, 0, -1]) cylinder(d = 6, h = 7);
        }
}

// Standalone render; scenario files set SMART_CLIP_SCENARIO before including.
if (is_undef(SMART_CLIP_SCENARIO)) sensor_clip();
