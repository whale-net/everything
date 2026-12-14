#!/usr/bin/env bash
# Plants known device secrets, drives enrolment / credential exchange / offers
# (incl. refusal and failure paths) and fails if any secret appears in
# device-api, api or emulator logs or spans, or if device_credential holds
# anything but irrecoverable hashes. Needs Docker (real TimescaleDB container).
set -euo pipefail
cd "$(dirname "$0")/../.."
exec bazel test --test_output=errors \
  //leaflab/deviceapi:deviceapi_integration_test \
  //leaflab/api:api_test \
  //leaflab/emulator:emulator_test \
  --test_filter=TestPlantedSecretsNeverLeak "$@"
