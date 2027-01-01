// Fit scenario for the smart pot and its sensor clip, swept by scad_sim_test.
// Each `check` branch renders empty geometry when its constraint holds.
SMART_POT_SCENARIO = true;
SMART_CLIP_SCENARIO = true;
include <smart_pot.scad>
include <sensor_clip.scad>

check = "liner";
probe_margin = 0.25;
probe_inner = 0.05;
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

module rail_shelves() {
    for (a = mount_angles)
        mount_at(a)
            translate([-mount_embed, -(mount_rail_w/2 + mount_stop_over),
                       -mount_stop_t])
                cube([mount_embed + mount_rail_t + mount_stop_over,
                      mount_rail_w + 2*mount_stop_over, mount_stop_t]);
}

module drain_cut() {
    translate([0, 0, -eps]) cylinder(d = drain_d, h = floor_t + 2*eps);
}

module rail_grown(grow) {
    // Rail dovetail and shank grown outward by `grow`.
    linear_extrude(height = mount_rail_h)
        offset(delta = grow) union() {
            polygon(rail_profile());
            translate([-mount_embed, -mount_rail_neck/2])
                square([mount_embed, mount_rail_neck]);
        };
}

module shelf_probe() {
    // Point that must sit inside the rail's stop shelf 18 mm below the rim.
    // Use the rail opposite the mux bay so the bay cannot stand in for it.
    rz = liner_h - 18;
    a = mount_angles[len(mount_angles) - 1];
    r = r_crest(rz);
    translate([r * cos(a), r * sin(a), rz])
        rotate([0, 0, a])
            translate([0.5, -0.5, -mount_stop_t + 0.5])
                cube([2, 1, 1]);
}

module floor_collisions() {
    // Bay, rail shelf, drain, sockets and standoffs must not intrude on each
    // other. Each pair is a union so any overlap renders non-empty.
    intersection() { bay_solid(); rail_shelves(); }
    intersection() { bay_solid(); drain_cut(); }
    intersection() { bay_solid(); foot_socket_cuts(); }
    intersection() { bay_solid(); standoffs(); }
    intersection() { rail_shelves(); drain_cut(); }
    intersection() { rail_shelves(); foot_socket_cuts(); }
    intersection() { rail_shelves(); standoffs(); }
    intersection() { drain_cut(); foot_socket_cuts(); }
    intersection() { drain_cut(); standoffs(); }
    intersection() { foot_socket_cuts(); standoffs(); }
    intersection() { standoffs(); liner_solid(); }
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
} else if (check == "parts") {
    // The clip seated on the rim rail clears the pot shell and the rail.
    intersection() {
        translate([0, 0, 0.01]) // hair gap above the stop shelf
            sensor_clip(mount_angles[0]);
        smart_pot();
    }
    // A rail grown to just under its designed clearance still fits the clip's
    // dovetail channel, so the clearance is not silently zeroed.
    intersection() {
        sensor_clip(mount_angles[0]);
        mount_at(mount_angles[0]) rail_grown(0.30);
    }
} else if (check == "rail") {
    // The rail's stop shelf rides 18 mm below the rim at every liner size, so
    // the pot and the clip agree on the mount height.
    difference() {
        shelf_probe();
        smart_pot();
    }
} else if (check == "collisions") {
    assert(standoff_ring_d/2 + standoff_d/2 <= liner_base_d/2,
           "standoffs must sit under the liner base");
    floor_collisions();
} else {
    assert(false, str("Unknown pot fit check: ", check));
}
