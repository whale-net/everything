// Render-only assembled preview: pot shell with the mux in its bay, the add-on
// sensor box slid onto the rim expansion rail holding the SHT31-D
// (temperature/humidity) and BH1750 (light), a soil probe standing in the
// liner, and the leads running off to a distant controller board.
// Not a printed part.
SMART_POT_SCENARIO = true;
SMART_SENSOR_BOX_SCENARIO = true;
include <smart_pot.scad>
include <pot_sensor_box.scad>

// Select one group to export a coloured preview part, or "all" for the scene.
preview_part = "all";

liner_z0 = floor_t + standoff_h;
port_y = bay_inner_w/2 + bay_wall;
box_angle = sbox_clip_angle;

// World position of a point given in the mount_at(a) frame.
function mount_pt(x, y, z, a) =
    let (r = r_crest(mount_z0) + x * cos(wall_tilt) + z * sin(wall_tilt))
    [r * cos(a) - y * sin(a),
     r * sin(a) + y * cos(a),
     mount_z0 - x * sin(wall_tilt) + z * cos(wall_tilt)];
function box_pt(x, y, z) = mount_pt(x, y, z, box_angle);
function bay_pt(x, y, z) = mount_pt(x, y, z, 0);
function around(z, ang, out = 4) =
    [ (r_crest(z) + out) * cos(ang),
      (r_crest(z) + out) * sin(ang), z ];

module wire(pts, d = 3.0, col = "#1b1b1b") {
    color(col)
        for (i = [0 : len(pts) - 2])
            hull() {
                translate(pts[i]) sphere(d = d, $fn = 12);
                translate(pts[i + 1]) sphere(d = d, $fn = 12);
            }
}

module mux_board() {
    // TCA9548A HW-617 on the bay's boss face, PCB parallel to the back wall.
    mount_at(0) translate([bay_cav0, 0, bay_z]) {
        color("#1f7a3d")
            translate([0, -board_w/2, -board_h/2])
                cube([1.6, board_w, board_h]);
        color("#242424")
            translate([1.6, -board_w/2 + 1, -board_h/2 + 4])
                cube([7.5, 2.54, board_h - 8]);
        color("#242424")
            translate([1.6, board_w/2 - 3.54, -board_h/2 + 4])
                cube([7.5, 2.54, board_h - 8]);
        color("#0d0d0d")
            translate([2.2, -2.5, -5]) cube([1.5, 5, 10]);
        for (sy = [-1, 1], sz = [-1, 1])
            color("#c8c8c8")
                translate([1.6, sy*(board_w/2 - board_hole_inset),
                           sz*(board_h/2 - board_hole_inset)])
                    rotate([0, 90, 0]) cylinder(d = 3, h = 1.4);
    }
}

module sensor_boards() {
    // SHT31-D (temperature/humidity) and BH1750 (light) seated on their holder
    // ledges after dropping in through the top slots.
    mount_at(box_angle) {
        x = sbox_board_x - sbox_pcb_t/2;
        z = sbox_floor + sbox_hold_h;
        color("#2a7ab0")
            translate([x, sbox_sht_y - sht31_w/2, z])
                cube([sbox_pcb_t, sht31_w, sht31_h]);
        color("#e8e8e0")
            translate([x + sbox_pcb_t, sbox_sht_y - 3, z + 2])
                cube([1.0, 6, 5]);
        color("#2a7ab0")
            translate([x, sbox_light_y - bh1750_w/2, z])
                cube([sbox_pcb_t, bh1750_w, bh1750_h]);
    }
}

module sensor_lid_detached() {
    mount_at(box_angle)
        translate([sbox_front + 14, 0, sbox_h/2])
            rotate([0, 90, 0]) sbox_lid();
}

module sensor_lid_fitted() {
    mount_at(box_angle)
        translate([sbox_front, 0, sbox_h/2])
            rotate([0, 90, 0]) sbox_lid();
}

module liner_ring() {
    color("#8a8a8a") translate([0, 0, liner_z0])
        linear_extrude(height = liner_h, scale = liner_top_d / liner_base_d)
            difference() {
                circle(d = liner_base_d);
                circle(d = liner_base_d - 3);
            }
}

module soil_fill() {
    color("#4a3524") translate([0, 0, liner_z0 + 6])
        cylinder(d = liner_base_d + 8, h = liner_h - 30);
}

module soil_probe() {
    // Capacitive soil probe standing near the liner wall, lead over the rim.
    x = -28; y = 22;
    color("#d8d4c8")
        translate([x, y, liner_z0 + 24]) cylinder(d = 10, h = 26);
    color("#bfc4c8")
        translate([x, y, liner_z0 + 12]) cylinder(d = 6, h = 14);
    color("#b9b3a6")
        translate([x, y, liner_z0 + 50]) cylinder(d = 6, h = 4);
}

module remote_board() {
    // ESP32 dev board lying flat on the table, standing in for the controller.
    translate([5, -175, 0]) rotate([0, 0, 12]) {
        color("#1f7a3d") translate([-30, -15, 0]) cube([60, 30, 1.6]);
        color("#3d3d3d") translate([-28, -12, 1.6]) cube([24, 24, 3]);
        color("#c9b27a") translate([-36, -7, 1.6]) cube([6, 14, 1.6]);
        color("#161616") translate([0, -12, 1.6]) cube([2.54, 24, 8]);
        color("#161616") translate([12, -12, 1.6]) cube([2.54, 24, 8]);
    }
}

module sensor_leads() {
    // Both sensor leads leave the box top exits and run down to the bay's +Y
    // side cable slots.
    wire([box_pt(sbox_cable_x, sbox_sht_y, sbox_h - 1),
          box_pt(sbox_cable_x - 1, sbox_sht_y, sbox_h + 8),
          around(86, 25), around(70, 32), around(56, 36),
          bay_pt(port_x, port_y + 0.5, bay_z - 12.5)], 2.6, "#b03030");
    wire([box_pt(sbox_cable_x, sbox_light_y, sbox_h - 1),
          box_pt(sbox_cable_x - 1, sbox_light_y, sbox_h + 8),
          around(86, 18), around(70, 26), around(56, 30),
          bay_pt(port_x, port_y + 0.5, bay_z + 12.5)], 2.6, "#c8a020");
}

module soil_lead() {
    // Soil probe lead out over the rim, down the shell and off to the board.
    wire([[-28, 22, liner_z0 + 54],
          [-30, 28, liner_z0 + liner_h - 4],
          [-18, 44, liner_z0 + liner_h + 4],
          [-2, 56, 96],
          [20, 66, 74],
          [36, 62, 34],
          [30, 20, 8],
          [10, -110, 14],
          [8, -160, 10]], 2.6, "#2f6fb0");
}

module power_lead() {
    // Main bus (VIN/GND/SDA/SCL) out the power slot to the distant board.
    wire([bay_pt(port_x, -port_y - 0.5, bay_z),
          bay_pt(port_x + 8, -30, bay_z - 6),
          [75, -60, 28],
          [42, -110, 12],
          [18, -158, 6]], 3.4, "#141414");
}

module preview_all() {
    color("burlywood") smart_pot();
    sensor_box(box_angle);
    mux_board();
    sensor_boards();
    sensor_lid_detached();
    liner_ring();
    soil_fill();
    soil_probe();
    remote_board();
    sensor_leads();
    soil_lead();
    power_lead();
}

if (preview_part == "all") preview_all();
else if (preview_part == "pot") smart_pot();
else if (preview_part == "box") sensor_box(box_angle);
else if (preview_part == "mux") mux_board();
else if (preview_part == "sensors") sensor_boards();
else if (preview_part == "lid") sensor_lid_detached();
else if (preview_part == "lid_fitted") sensor_lid_fitted();
else if (preview_part == "liner") liner_ring();
else if (preview_part == "soilfill") soil_fill();
else if (preview_part == "probe") soil_probe();
else if (preview_part == "remote") remote_board();
else if (preview_part == "cables") { sensor_leads(); soil_lead(); power_lead(); }
