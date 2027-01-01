// Fit scenario for the smart pot and its sensor clip, swept by scad_sim_test.
// Each `check` branch renders empty geometry when its constraint holds.
SMART_POT_SCENARIO = true;
SMART_CLIP_SCENARIO = true;
include <smart_pot.scad>
include <sensor_clip.scad>

check = "liner";

if (check == "liner") {
    // TODO: liner solid of the given size vs pot is empty.
} else if (check == "growth") {
    // TODO: probe grown past the designed clearance lies inside pot material.
} else if (check == "parts") {
    // TODO: sensor clip seated on the rail vs pot is empty.
} else if (check == "collisions") {
    // TODO: bay, rail shelf, drain, sockets and standoffs are pairwise disjoint.
} else {
    assert(false, str("Unknown pot fit check: ", check));
}
