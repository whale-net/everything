// Render-only assembled preview: pot plus the sensor clip clipped onto the
// mux-side rail. The opposite rail remains empty for a future chopstick holder.
use <smart_pot.scad>
use <sensor_clip.scad>

include <mount.scad>

smart_pot();
sensor_clip(0);
