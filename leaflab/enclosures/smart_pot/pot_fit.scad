// Fit scenario for the smart pot, swept by scad_sim_test.
// Each `check` branch renders empty geometry when its constraint holds.
SMART_POT_SCENARIO = true;
SMART_SENSOR_BOX_SCENARIO = true;
include <smart_pot.scad>
include <pot_sensor_box.scad>
use <../../../tools/openscad/checks.scad>

check = "liner";
probe_margin = 0.25;
probe_inner = 0.05;
box_angle = mount_angles[0];
box_back_gap = 1.3;       // Widest gap allowed between the box and the shell
liner_z0 = floor_t + standoff_h + 0.01; // hair gap avoids a coplanar hit

module liner_solid() {
    // Conical liner resting on the four standoffs.
    translate([0, 0, liner_z0])
        linear_extrude(height = liner_h,
                       scale = liner_top_d / liner_base_d)
            circle(d = liner_base_d);
}

module cavity_probe(margin = 0) {
    // Inner cavity surface offset outward by `margin`.
    r0 = r_in(floor_t) + margin;
    r1 = r_in(liner_h) + margin;
    translate([0, 0, floor_t])
        linear_extrude(height = liner_h - floor_t, scale = r1 / r0)
            circle(r = r0);
}

module rails() {
    for (a = mount_angles) mount_at(a) mount_rail();
}

module drain_cut() {
    translate([0, 0, -eps]) cylinder(d = drain_d, h = floor_t + 2*eps);
}

module sensor_box_raised(up) {
    // Box lifted along its rail; the hair gap avoids a coplanar hit.
    mount_at(box_angle) translate([0, 0, up + 0.01]) sensor_box_part(box_angle);
}

module shelf_probe() {
    // Slab just under the seat of the rail opposite the mux bay, so the bay
    // cannot stand in for it.
    mount_at(mount_angles[len(mount_angles) - 1])
        translate([mount_rail_t, -mount_rail_w/2, -0.6])
            cube([1, mount_rail_w, 0.5]);
}

module bay_back_probe() {
    // Thin layer on the shell behind the full height of the mux bay.
    intersection() {
        mount_at(0)
            translate([-20, -bay_ow/2 + 0.5, bay_bottom_z + 0.5])
                cube([22, bay_ow - 1, bay_oh - 1]);
        difference() {
            pot_outer_solid(0.5);
            pot_outer_solid(0.05);
        }
    }
}

module box_back_probe() {
    // Thin layer following the shell behind both flanks of the seated box.
    intersection() {
        mount_at(box_angle)
            for (s = [-1, 1])
                translate([-10, s*15 - 2, 1]) cube([14, 4, sbox_h - 2]);
        difference() {
            pot_outer_solid(box_back_gap + 0.2, liner_h + 2*sbox_h);
            pot_outer_solid(box_back_gap, liner_h + 2*sbox_h);
        }
    }
}

if (check == "liner") {
    // The liner of the given size sits inside the cavity.
    intersection() {
        smart_pot();
        liner_solid();
    }
} else if (check == "growth") {
    // A shell grown past the designed clearance must land in pot material:
    // the band just outside the cavity is fully covered by the pot.
    difference() {
        cavity_probe(probe_margin);
        cavity_probe(probe_inner);
        smart_pot();
    }
} else if (check == "rail") {
    // The stop shelf stands out under the whole rail at every liner size.
    must_cover() {
        smart_pot();
        shelf_probe();
    }
} else if (check == "proud") {
    // The pot wall must not swallow the dovetail it carries.
    no_merge() {
        pot_outer_solid();
        mount_at(0) translate([0.01, 0, 0]) mount_dovetail();
    }
} else if (check == "bay") {
    // Mux bay pockets and screw pilots must not break into the liner cavity.
    no_merge() {
        inner_cavity();
        mount_at(0) {
            bay_cavity();
            bay_slots();
            bay_screw_holes();
        }
    }
} else if (check == "mux") {
    // Solder joints under the mux header rows (1.27 mm in from the long edges)
    // stay off the bay and its bosses, so the board seats flat.
    no_merge() {
        smart_pot();
        mount_at(0)
            for (i = [-5.5 : 5.5], s = [-1, 1])
                translate([bay_cav0 - 1.5, s * (board_w/2 - 1.27),
                           bay_z + i * 2.54])
                    rotate([0, 90, 0]) cylinder(d = 2, h = 1.49);
    }
} else if (check == "fused") {
    // The mux bay joins the wall over its full height, with no gap behind it.
    must_cover() {
        smart_pot();
        bay_back_probe();
    }
} else if (check == "sbox") {
    // The sensor box clears the pot when seated and all the way up its rail.
    for (up = [0, 2, 6, 10, 14, 18])
        no_merge() {
            smart_pot();
            sensor_box_raised(up);
        }
} else if (check == "parallel") {
    // The seated box follows the wall: no gap opens anywhere down its back.
    must_cover() {
        sensor_box(box_angle);
        box_back_probe();
    }
} else if (check == "collisions") {
    assert(standoff_ring_d/2 + standoff_d/2 <= liner_base_d/2,
           "standoffs must sit under the liner base");
    no_merge() {
        union() { mount_at(0) bay_solid(); rails(); }
        drain_cut();
        foot_socket_cuts();
        standoffs();
    }
    no_merge() {
        standoffs();
        liner_solid();
    }
} else {
    assert(false, str("Unknown pot fit check: ", check));
}
