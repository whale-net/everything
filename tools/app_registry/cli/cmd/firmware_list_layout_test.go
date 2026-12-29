package cmd

import (
	"bytes"
	"regexp"
	"testing"
)

// tools/firmware/root_slots.py reads this header during a firmware release.
func TestFirmwareListHeaderMatchesRootRotationCheck(t *testing.T) {
	var out bytes.Buffer
	if err := renderFirmwareRows(&out, []firmwareRow{{Build: 7, Version: "v1", Envs: []string{"dev", "prod"}}}, 7); err != nil {
		t.Fatal(err)
	}
	want := regexp.MustCompile(`^BUILD +VERSION +PROMOTED TO +NOTES *\n7 +v1 +dev,prod +\n$`)
	if !want.MatchString(out.String()) {
		t.Errorf("firmware list layout changed; update root_slots.parse_list: %q", out.String())
	}
}
