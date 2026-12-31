// Optional glue-in feet for the smart pot. Print four, glue the pegs into the
// four sockets on the dished underside to lift the rim a little further off
// wet surfaces. The pegs are sized for the default 8 mm sockets.
$fn = 48;

foot_socket_d = 8.0;
peg_d = foot_socket_d - 0.5;   // Slip fit with glue
peg_h = 2.6;
foot_h = 4.5;
foot_d = 14;

module foot() {
    cylinder(d = foot_d, h = foot_h);
    translate([0, 0, foot_h])
        cylinder(d = peg_d, h = peg_h);
}

for (x = [-18, 18], y = [-18, 18])
    translate([x, y, 0]) foot();
