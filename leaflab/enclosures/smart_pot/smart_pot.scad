// Smart-pot outer shell — a parametric faceted pot that wraps a dark nursery
// pot liner. Bottom drain hole and standoffs keep the liner out of runoff;
// one flat side carries the TCA9548A mux bay and a small air/light sensor pod;
// the opposite flat side has a chopstick-sized hole for an elevated light
// sensor. All dimensions are millimetres.

/* [Pot] */
liner_base_d = 90;        // Liner pot bottom diameter
liner_top_d = 120;        // Liner pot top diameter
liner_h = 100;            // Liner pot height
liner_clearance = 1.5;    // Gap per flat between liner and shell
wall = 2.4;
floor_t = 2.0;
sides = 8;                // Extruded polygon sides; one flat faces +/-X

/* [Drainage] */
drain_d = 34;             // Bottom drain hole
standoff_h = 6;           // Raises the liner above runoff
standoff_d = 9;
standoff_ring_d = 64;     // Diameter across opposite standoffs
standoff_n = 4;

/* [Mux bay — TCA9548A HW-617, side mounted] */
bay_z = 58;
bay_inner_w = 34;         // Y, clears the 21.4 mm board
bay_inner_h = 38;         // Z, clears the 31.5 mm board
bay_inner_depth = 20;     // X, clears the 6 mm header plus boards
bay_wall = 2.4;
board_standoff = 4.0;     // Boss height behind the mux PCB
board_w = 21.4;           // TCA9548A PCB width (short edge)
board_h = 31.5;           // TCA9548A PCB length (long edge)
board_hole_inset = 4.5;   // M3 holes, diagonal corners
screw_d = 2.8;            // M3 self-tapping pilot

/* [Sensor pod — SHT31-D + BH1750, side mounted below the mux bay] */
pod_z = 22;
pod_inner_w = 32;         // Holds both breakouts side by side
pod_inner_h = 20;
pod_inner_depth = 11;
pod_wall = 2.0;

/* [Chopstick hole — opposite side] */
chop_d = 8.2;             // Fits a standard 7-8 mm chopstick
chop_z = 80;
chop_boss_d = 14;

/* [Quality] */
$fn = 96;

eps = 0.05;
apothem_cos = cos(180/sides);

// Liner radius sits on the inner flat; the shell wraps it with constant wall.
function in_apothem(z) = liner_base_d/2 + liner_clearance
    + ((liner_top_d - liner_base_d)/2) * z / liner_h;
function out_apothem(z) = in_apothem(z) + wall;

module frustum_apothem(a0, a1, h, z0 = 0) {
    r0 = a0 / apothem_cos;
    r1 = a1 / apothem_cos;
    translate([0, 0, z0]) linear_extrude(height = h, scale = r1/r0, $fn = sides)
        rotate([0, 0, 180/sides]) circle(r = r0, $fn = sides);
}

module shell() {
    difference() {
        frustum_apothem(out_apothem(0), out_apothem(liner_h), liner_h);
        translate([0, 0, floor_t])
            frustum_apothem(in_apothem(floor_t), in_apothem(liner_h + 1),
                            liner_h + 1 - floor_t);
        translate([0, 0, -eps]) cylinder(d = drain_d, h = floor_t + 2*eps);
    }
}

module standoffs() {
    for (i = [0 : standoff_n - 1])
        translate([standoff_ring_d/2 * cos(360*i/standoff_n),
                   standoff_ring_d/2 * sin(360*i/standoff_n), floor_t])
            cylinder(d = standoff_d, h = standoff_h);
}

module bay_solid() {
    x0 = out_apothem(bay_z) - 1.5;
    x1 = out_apothem(bay_z) + 0.6 + bay_inner_depth;
    ow = bay_inner_w + 2*bay_wall;
    oh = bay_inner_h + 2*bay_wall;
    translate([x0, -ow/2, bay_z - oh/2]) cube([x1 - x0, ow, oh]);
    // Screw bosses around the four M3 holes.
    for (sy = [-1, 1], sz = [-1, 1])
        translate([out_apothem(bay_z) + 0.6,
                   sy * (board_w/2 - board_hole_inset),
                   bay_z + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0])
                cylinder(d = 6.5, h = board_standoff);
}

module bay_cavity() {
    translate([out_apothem(bay_z) + 0.6, -bay_inner_w/2, bay_z - bay_inner_h/2])
        cube([bay_inner_depth + eps, bay_inner_w, bay_inner_h]);
}

module bay_holes() {
    // Leftover drills: M3 pilot holes, sensor wire exits, lid screw pilot.
    for (sy = [-1, 1], sz = [-1, 1])
        translate([out_apothem(bay_z) + 0.6 + board_standoff - 6,
                   sy * (board_w/2 - board_hole_inset),
                   bay_z + sz * (board_h/2 - board_hole_inset)])
            rotate([0, 90, 0]) cylinder(d = screw_d, h = 6 + eps);
    // Wire exits in the bay floor: two sensor leads and the soil probe.
    for (y = [-9, 0, 9])
        translate([out_apothem(bay_z) + 8, y, bay_z - bay_inner_h/2 - bay_wall - eps])
            cylinder(d = (y == 0 ? 6 : 4.2), h = bay_wall + 2*eps);
    // Vent / light slots in the bay floor.
    for (y = [-10 : 5 : 10])
        translate([out_apothem(bay_z) + 15, y - 1.5, bay_z - bay_inner_h/2 - bay_wall - eps])
            cube([2, 3, bay_wall + 2*eps]);
}

module pod_solid() {
    x0 = out_apothem(pod_z) - 1.2;
    x1 = out_apothem(pod_z) + 0.3 + pod_inner_depth;
    ow = pod_inner_w + 2*pod_wall;
    oh = pod_inner_h + 2*pod_wall;
    translate([x0, -ow/2, pod_z - oh/2]) cube([x1 - x0, ow, oh]);
}

module pod_cavity() {
    translate([out_apothem(pod_z) + 0.3, -pod_inner_w/2, pod_z - pod_inner_h/2])
        cube([pod_inner_depth + eps, pod_inner_w, pod_inner_h]);
}

module pod_ledges() {
    // Bottom ledges the breakouts rest on, set against the back wall.
    for (y = [-8, 8])
        translate([out_apothem(pod_z) + 0.3, y - 6.5,
                   pod_z - pod_inner_h/2])
            cube([6, 13, 1.6]);
}

module pod_holes() {
    // Wire exits through the pod floor.
    for (y = [-8, 8])
        translate([out_apothem(pod_z) + 6, y, pod_z - pod_inner_h/2 - pod_wall - eps])
            cylinder(d = 5, h = pod_wall + 2*eps);
}

module chopstick_boss() {
    cx = out_apothem(chop_z);
    translate([-(cx + 4), 0, chop_z]) rotate([0, 90, 0])
        cylinder(d = chop_boss_d, h = 4.5);
}

module chopstick_hole() {
    cx = out_apothem(chop_z);
    translate([-(cx + 5), 0, chop_z]) rotate([0, 90, 0])
        cylinder(d = chop_d, h = cx + 5 - in_apothem(chop_z) + 1);
}

module smart_pot() {
    color("burlywood")
        difference() {
            union() {
                shell();
                standoffs();
                bay_solid();
                pod_solid();
                pod_ledges();
                chopstick_boss();
            }
            bay_cavity();
            bay_holes();
            pod_cavity();
            pod_holes();
            chopstick_hole();
        }
}

// Standalone render.
smart_pot();
