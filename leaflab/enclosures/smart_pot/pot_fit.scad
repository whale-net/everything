// Fit scenario for the smart pot, swept by scad_sim_test.
// Each `check` branch renders empty geometry when its constraint holds.
SMART_POT_SCENARIO = true;
include <smart_pot.scad>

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
            rotate([90, 0, 0])
                linear_extrude(height = mount_rail_w + 2*mount_stop_over,
                               center = true)
                    polygon([[-mount_embed, -mount_stop_t],
                             [0, -mount_stop_t],
                             [mount_stop_t, 0],
                             [-mount_embed, 0]]);
}

module drain_cut() {
    translate([0, 0, -eps]) cylinder(d = drain_d, h = floor_t + 2*eps);
}

module shelf_probe() {
    // Point that must sit inside the rail's stop shelf 18 mm below the rim.
    // Use the rail opposite the mux bay so the bay cannot stand in for it.
    rz = liner_h - 18;
    a = mount_angles[len(mount_angles) - 1];
    r = r_crest(rz);
    translate([r * cos(a), r * sin(a), rz])
        rotate([0, 0, a])
            translate([2, -0.5, -1]) cube([1, 1, 0.5]);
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
} else if (check == "sbox") {
    // The fused sensor box stays clear of the liner cavity and its lid plug
    // fits the opening.
    intersection() {
        sbox_at() sbox_cavity();
        cavity_probe(0);
    }
    intersection() {
        sbox_at() sbox_cavity();
        liner_solid();
    }
    intersection() {
        sbox_at() translate([sbox_front + 0.05, 0, sbox_h/2])
            rotate([0, 90, 0]) sbox_lid();
        smart_pot();
    }
    // Both boards clear the box material when seated on the holder ledges.
    intersection() {
        sbox_at() {
            translate([sbox_board_x - sbox_pcb_t/2,
                       sbox_sht_y - sht31_w/2,
                       sbox_floor + sbox_hold_h + 0.05])
                cube([sbox_pcb_t, sht31_w, sht31_h]);
            translate([sbox_board_x - sbox_pcb_t/2,
                       sbox_light_y - bh1750_w/2,
                       sbox_floor + sbox_hold_h + 0.05])
                cube([sbox_pcb_t, bh1750_w, bh1750_h]);
        }
        smart_pot();
    }
} else if (check == "rail") {
    // The rail's stop shelf rides 18 mm below the rim at every liner size.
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
