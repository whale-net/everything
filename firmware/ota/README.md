# firmware/ota

OTA receive path for ESP32 boards.

- `envelope.h` - signed image format (160-byte header + app image).
- `ota_policy.h` - accept/reject rules, download backoff, rolled-back build retry limit. Unprompted (periodic) checks never repeat a build already tried or rolled back.
- `receiver.h` / `updater.h` - streaming verify-then-write, 3-attempt download, deferred mark-valid (5 min), persisted state interfaces. Host-tested.
- `esp32_ota.cc` - device glue (esp_ota, mbedtls ECDSA P-256, HTTPS, NVS).

Signing: `bazel run //tools/firmware:sign_image -- sign --key KEY.pem --target esp32-elegoo --channel dev --build N in.bin out.ota`.
Dev private key lives on the operator workstation only (`sign_image keygen`); its public half is `firmware/network/keys/dev.pem`. The two production public keys are `keys/prod_slot_0.pem` and `prod_slot_1.pem` (an empty file is an unprovisioned slot); `signing_keys.cc` is generated from the three files. A prod image is accepted if either production key signed it. Rotation: `leaflab/sensorboard/README.md`.

Tests: `bazel test //firmware/ota/... //tools/firmware:sign_image_test`. Build: `bazel build //leaflab/sensorboard:sensorboard_bin --config=esp32`.
