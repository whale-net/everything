package release

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"time"
)

var plainVersionRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// FirmwareBuildNumber derives the u32 firmware build number for a plan.
// Prod: MAJOR*1,000,000 + MINOR*1,000 + PATCH from a plain vX.Y.Z version.
// Dev: Unix seconds from now, any version string accepted. It never allocates
// or reads a counter.
func FirmwareBuildNumber(app, version string, dev bool, now func() time.Time) (uint32, error) {
	if dev {
		sec := now().Unix()
		if sec <= 0 || sec > math.MaxUint32 {
			return 0, fmt.Errorf("firmware app %q: dev build number %d does not fit u32 or is not positive; check the planner clock", app, sec)
		}
		return uint32(sec), nil
	}
	m := plainVersionRe.FindStringSubmatch(version)
	if m == nil {
		return 0, fmt.Errorf("firmware app %q version %q: plain vMAJOR.MINOR.PATCH only (no pre-release or build suffix); allocate a plain version", app, version)
	}
	var parts [3]uint64
	for i := range parts {
		v, err := strconv.ParseUint(m[i+1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("firmware app %q version %q: build number must fit u32; choose a smaller MAJOR", app, version)
		}
		parts[i] = v
	}
	major, minor, patch := parts[0], parts[1], parts[2]
	if minor >= 1000 || patch >= 1000 {
		return 0, fmt.Errorf("firmware app %q version %q: MINOR and PATCH must be below 1000; choose the next MAJOR", app, version)
	}
	if major > math.MaxUint32/1_000_000 {
		return 0, fmt.Errorf("firmware app %q version %q: build number must fit u32 (max 4294967295); choose a smaller MAJOR", app, version)
	}
	n := major*1_000_000 + minor*1_000 + patch
	if n > math.MaxUint32 {
		return 0, fmt.Errorf("firmware app %q version %q: build number must fit u32 (max 4294967295); choose a smaller MAJOR", app, version)
	}
	return uint32(n), nil
}
