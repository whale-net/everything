// Geometry checks for scad_sim_test scenarios. Each module renders empty
// geometry when its rule holds, and the offending volume when it does not.

module no_merge() {
    // Children must stay apart: renders every pairwise overlap.
    for (i = [0 : 1 : $children - 2], j = [i + 1 : 1 : $children - 1])
        intersection() {
            children(i);
            children(j);
        }
}

module must_cover() {
    // The first child must contain the second: renders what sticks out.
    difference() {
        children(1);
        children(0);
    }
}
