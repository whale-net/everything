use <../scad/hinge.scad>

angle = 0;

// The moving arm must stay clear of the base through the hinge's full travel.
intersection() {
    hinge_base();
    hinge_arm(angle);
}
