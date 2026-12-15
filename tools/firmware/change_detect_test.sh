#!/bin/bash
# Firmware sources must reach the firmware app metadata via rdeps; image apps are unaffected.
set -eu
d="${TEST_SRCDIR}/${TEST_WORKSPACE}/tools/firmware"
fw=//tools/firmware/testdata/change_detect:fake_provenance
img=//demo/hello_go:hello-go_metadata
grep -qx "$fw" "$d/testdata/change_detect/lib_source_rdeps" || { echo "firmware lib source change does not reach $fw"; exit 1; }
grep -qx "$img" "$d/image_app_rdeps" || { echo "image app lost its own rdeps edge"; exit 1; }
