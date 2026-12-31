# Sensorboard

ESP32 firmware that reads I2C sensors and logs readings via `pw_log`.
Currently reads a BH1750 ambient light sensor (lux) at I2C address `0x23`.

---

## Hardware

**Board:** Elegoo ESP32 (CP2102 USB-UART)

**BH1750 wiring:**

| BH1750 pin | ESP32 pin | Notes |
|------------|-----------|-------|
| VCC | 3.3V | — |
| GND | GND | — |
| SDA | D21 (GPIO 21) | Pull-up resistor required (4.7 kΩ to 3.3V) |
| SCL | D22 (GPIO 22) | Pull-up resistor required (4.7 kΩ to 3.3V) |
| ADDR | GND | Selects I2C address 0x23 (VCC → 0x5C) |

**Pin layout note:** On the ESP32 DevKit right-side header, the order is D23 → D22 → TX0 → RX0 → D21. TX0 is GPIO 1, not GPIO 21 — SDA goes to D21, which is two pins below D22 (past RX0).

If you're unsure about wiring, flash the I2C scanner first:
```bash
bazel run //tools/firmware/esp32/i2c_scanner:flash -- /dev/ttyUSB0
screen /dev/ttyUSB0 115200
# Expected: INF  Device found at 0x23
```

---

## WiFi and MQTT Setup

Credentials are stored in the ESP32's NVS partition, separate from the firmware binary. This means they survive firmware reflashes and are never baked into the `.bin`.

### Provision credentials (once per device)

Wi-Fi credentials and an enrolment code are all a board needs:

```bash
bazel run //leaflab/sensorboard:provision -- /dev/ttyUSB0 \
  --wifi-ssid MySSID --wifi-pass MyPassword --enrol-code ABC123
```

The tool reads the board's NVS partition (0x9000), changes only the settings you name, and writes it back. Anything not named (pushed sensor config in `config`, the current `dev_ota` in `update`) is left as it was. It never writes the identity partition.

- Minimal set: `--wifi-ssid`, `--wifi-pass`, `--enrol-code` (namespace `creds`).
- Optional overrides: `--api-host` (flag) and the broker keys `mqtt_host`, `mqtt_port`, `mqtt_tls` (positional `key=value`).
- Set: `--dev-ota on|off` (namespace `update`, key `dev_ota`).
- Clear: `--clear KEY` (repeatable), e.g. `--clear enrol_code --clear dev_ota`.
- Other `creds` keys: positional `key=value`, e.g. `mqtt_host=192.168.1.42`.

**No overrides needed for prod:** an omitted key falls back to the broker endpoint returned by `POST /v1/token`, then to the flashed build's compile-time defaults — `api_host` `device.leaflab.whalenet.dev`, broker `rmq.whalenet.dev:40006` over TLS. `provision.py` cannot inspect a flashed binary's defaults, so it only reports the keys it was given. The on-device hotspot portal form (M7b, below) uses the same optional-override model.

Test: `bazel test //leaflab/sensorboard:provision_test`.

### Alternative: compile-time credentials (boards without NVS)

Add to `.bazelrc.local` (gitignored — never commit credentials):

```
build --define=WIFI_SSID=MyNetwork
build --define=WIFI_PASSWORD=MyPassword
```

Then swap `NVSCredentials` for `DefineCredentials` in `elegoo_config.cc` and add `//firmware/credentials:define_credentials` to the `BUILD.bazel` deps.

---

## Button and status LED

The BOOT button (GPIO 0) acts only while the firmware is running. Holding it through a reset or power-on enters the ROM download mode instead.

| Action | Result |
|--------|--------|
| Release within 5 s | Restart |
| Hold 5 s or more | Provisioning mode (the LED changes at the 5 s mark) |

A board with no Wi-Fi network stored enters provisioning mode at boot.

In provisioning mode the board opens a WPA2 hotspot named after its device ID (`leaflab-<mac>`), accepting only the sticker password written to the identity partition. Joining it should open the setup page (otherwise browse to `http://192.168.4.1/`). The page shows the device ID, running build, dev-update mode and the last enrolment and connection results, and whether each secret is set (never its value). Each setting (Wi-Fi network and password, server address, enrolment code, dev-update mode) is left unchanged unless you choose Set or Clear; saving restarts the board. Dev-update mode is for operators. The board resumes normal operation after 10 minutes with no station joined and no request, or 30 minutes after entering; a short press restarts it sooner. A board with no sticker password opens no hotspot and returns to normal at once.

The onboard blue LED (GPIO 2) shows the mode:

| Pattern | Mode |
|---------|------|
| One short flash every 3 s | Normal |
| Even, fast blink (2.5 per second) | Provisioning |
| Double flash every 1.5 s | Dev-update mode on |

Provisioning takes precedence over dev-update mode.

---

## CCS811 WAKE Pin

The CCS811 has a WAKE pin (active-low) that must be held low during I2C communication. In `elegoo_multiplex_config.cc` it is wired to GND (always asserted). This is safe for continuous wall-powered operation — WAKE is purely a power-saving feature for battery devices and has no effect on sensor health or longevity.

If GPIO control is needed (e.g. battery-powered board), pass `wake_assert`/`wake_release` lambdas to `CCS811Sensor` in the config file instead of tying WAKE to GND.

---

## Sensor Poll Interval

Default: **60 seconds** (suitable for production deployment).

To override locally, add to `.bazelrc.local` (gitignored):
```
build --copt=-DSENSOR_POLL_INTERVAL_MS=1000
```

---

## Build and Flash

```bash
# Build the flashable .bin
bazel build //leaflab/sensorboard:sensorboard_bin --config=esp32

# Flash to the board
bazel run //leaflab/sensorboard:flash -- /dev/ttyUSB0

# Re-enrol from scratch: erases the whole chip including the identity partition
# (device credential, anti-rollback mark) and writes a new identity image.
bazel run //leaflab/sensorboard:flash_reenrol_from_scratch -- /dev/ttyUSB0

# Monitor serial output (Ctrl-A K to exit)
screen /dev/ttyUSB0 115200
```

### Browser flash

A signed-in user can also flash from LeafLab's web UI (`GET /flash`) in current Chrome or Edge on Windows, macOS or Linux, with no flashing software installed beyond any USB serial driver the OS lacks. This browser path sits alongside the `flash`, `provision` and `flash_reenrol_from_scratch` targets above:

- **New board** writes firmware and a new identity, then shows the new sticker password once.
- **Routine re-flash** (the default for an existing board) replaces the firmware and any Wi-Fi or optional overrides entered or cleared, and leaves the device credential, anti-rollback mark, sticker password, pushed sensor config and dev-update mode unchanged.
- **Re-enrol from scratch** is never preselected, needs its own danger-zone confirmation, and erases the whole board before writing firmware and a new identity (destroying the device credential, anti-rollback mark, sticker password and all stored settings).

The browser path issues a fresh enrolment code automatically when the board cannot keep its credential, verifies everything written before reporting success, and tells the user whether the board came back on the flashed build. The Wi-Fi password, sticker password and device credential stay between browser and board and are never sent to LeafLab; enrolment codes are stored only as hashes. See [`leaflab/ui/README.md`](../ui/README.md) for the endpoints and CSP.

Browser flashing needs a release published with a complete USB flash set (bootloader, partitions, otadata and app, each with its digest) and promoted in that environment. A release recorded without the complete flash set stays over-the-air only; with no such release, or with an incompatible chip type or flash size, nothing is written.

Expected output:
```
INF  Sensor ready: light @ 0x23
INF  light: 142.5
INF  light: 141.8
```

**WSL2:** If `/dev/ttyUSB0` doesn't appear, see the [USB passthrough setup](../../tools/firmware/README.md#wsl2-usb-setup-one-time) in `tools/firmware/README.md`.

**WSL2 flash failures:** The serial monitoring daemon holds the port. Pause it before flashing and resume after:
```
serial_pause → bazel run :flash[_*] → serial_resume
```
If you're not using the serial daemon and still see `device disconnected or multiple access on port?`, check for a lingering process: `lsof /dev/ttyUSB0`.

---

## Dev over-the-air update

One command builds, dev-signs, uploads, offers and nudges a board that has dev-update mode on (set via USB provisioning), then waits for and prints its resulting build and update result. No USB needed.

```
bazel run //leaflab/sensorboard:dev_ota -- --board leaflab-<mac>
```

Prerequisites on the workstation:
- Dev signing key (`bazel run //tools/firmware:sign_image -- keygen ~/.config/leaflab/dev_signing_key.pem`, or `--key` / `LEAFLAB_DEV_SIGNING_KEY`). Its public half must be the one in `firmware/network/keys/dev.pem`.
- An API token: sign in to the LeafLab UI, open **API tokens**, create one with **Allow changes** ticked (a read-only token cannot upload or offer firmware), and copy it (shown once). Export it as `LEAFLAB_API_TOKEN` (CI sets the same variable from a secret). The token acts as you; the board must be owned by you.
- `--env dev` (the default) calls `dev-api.leaflab.whalenet.dev:443` over TLS, with no port-forward, and sends `LEAFLAB_API_TOKEN` as the bearer. `--env local` calls `localhost:50051` without auth (a Tilt stack in `GRPC_AUTH_MODE=none`).
- Overrides: `--api host:port` or `LEAFLAB_API_HOST` replaces the environment's host; `GRPC_AUTH_MODE` replaces its auth mode. A token is only accepted on `ListBoards`, `RequestDevUpload`, `QueueDevOffer`, `GetBoardFirmwareStatus` and `PushDeviceConfig`.

Verify it end to end: export the token, run `bazel run //leaflab/sensorboard:dev_ota -- --board leaflab-<mac>`, and confirm it prints the board's new build with result `applied`. To check the token alone, unset `LEAFLAB_API_TOKEN` and confirm `dev_ota` stops with "LEAFLAB_API_TOKEN is not set".

No S3 or RabbitMQ credentials are needed: leaflab-api presigns the upload, stores the offer (with the build's git commit, `-dirty` when the tree has uncommitted changes) and publishes the nudge.

Flags: `--build N` (default: unix time), `--timeout` (default 8m), `--target`, `--hardware-target`. It exits 0 only when the board reports the new build running with result `applied`; a rejection, download failure or rollback prints the reason and exits 1.

leaflab-api publishes `ota_check` on `leaflab/<device_id>/command` after storing the offer. That command makes the board check for an offer immediately, so a dev-mode board starts installing within a minute.

## How a board finds an update

| Trigger | Reconnects MQTT | Which builds it starts |
|---------|-----------------|------------------------|
| Login renewal (boot, then at 80% of the 24 h token life) | Yes | Any offer, within the rollback retry limit |
| `ota_check` command | No | Any offer, within the rollback retry limit |
| Periodic check, every 3-4 minutes (jittered) | No | Only a build not yet tried since boot and never rolled back |

The periodic check covers a command the board missed (the command is not retained), so an online board starts installing within five minutes of approval. A check is one `POST /v1/token` whose new login is kept for the next connect. A failed check waits for the next interval, and checks pause while renewal is backing off.

A download failure or rejection is retried only at a renewal, a restart or another `ota_check`, never by the periodic check.

Commands reach the board only while its firmware registers the message callback on the TLS client. A board on an older image ignores every command and config push over TLS: press reset (it installs a pending offer at boot) or flash it over USB once.

To verify: watch the serial log, run `dev_ota`, and expect `ota_check command received` within seconds. With the command blocked, the install still starts within five minutes.

## Rotating a board's credential

An operator publishes `rotate_credential` on `leaflab/<device_id>/command`. The board generates a replacement, stores it beside the current one, registers it with `POST /v1/credential/replace` and logs in with it at `/v1/token`. The first successful login makes the server refuse the old credential. Until then the board keeps the old one, and an interrupted rotation resumes after a restart. The board ignores the command while a freshly installed OTA image is still unconfirmed; send it again afterwards.

To verify, watch the serial log for `Rotate: credential replaced`, then check the board keeps publishing readings. `replacement refused, keeping current credential` means the server did not accept it.

## Rotating a trusted root

A board trusts exactly two TLS roots, one per slot file: `firmware/network/roots/slot_a.pem` and `slot_b.pem`. Each is a `Name: <label>` line followed by one PEM certificate. One release replaces one slot, over the air.

The build fails if both slots hold the same root, or if the two PEMs exceed the firmware's 4096-byte buffer (today's pair leaves about 270 bytes spare, so replacing a root with a larger one can fail). The release workflow's `Check root rotation` job fails, before approval is asked for, unless the released commit keeps a root of both the newest build ever promoted to prod and the previous recorded build.

1. Find which slot the broker and device-api certificates chain to today and **keep that one**: `openssl s_client -connect <host>:<port> -showcerts`. No check can tell this; replacing the root in use takes boards offline.
2. Overwrite only the other slot file with the new root, and set its `Name:` line.
3. `bazel test //firmware/network:trust_anchors_test` and `bazel build //leaflab/sensorboard:sensorboard_provenance`. The `trust_anchor_marker` in `bazel-bin/leaflab/sensorboard/sensorboard.provenance.json` must differ from the previous release's.
4. Release `leaflab/sensorboard` as usual and promote it. Its new marker makes each board show **Needs approval to keep working**.
5. Owners approve the release on the board page.
6. Confirm per board: it reports the new build and the new trust-anchor marker, and keeps publishing readings.
7. Only once every board reports the new marker, move the servers to a chain under the new root. Retire the old root in a later release by replacing its slot.

To try a root locally without committing it: `bazel build //leaflab/sensorboard:sensorboard_bin --config=esp32 --//firmware/network:root_slot_b=//path/to:test_root.pem`. The release workflow only sees the committed slot files, so don't change the defaults in `firmware/network/BUILD.bazel`.

## Rotating the production signing key

A board accepts a release signed by either production key: `firmware/network/keys/prod_slot_0.pem` or `prod_slot_1.pem`. A new key goes into the slot you are **not** signing with, ships in a release signed by the current key, and only then signs releases. The steps below assume slot 0 is current and slot 1 is the spare; swap them the next time. Both slots already hold a key: if you still have the private half of the spare one, boards trust it today, so start at step 6.

1. On the machine that will hold the key (never in the repo): `bazel run //tools/firmware:sign_image -- keygen /secure/path/prod_slot_1.pem`. It prints the public key. Keep an offline backup of the private key.
2. Replace `firmware/network/keys/prod_slot_1.pem` with that public key. `bazel build //leaflab/sensorboard:sensorboard_provenance`: the `trust_anchor_marker` must differ from the previous release's.
3. Merge, then deploy a `leaflab-api` built from that commit. It embeds both public keys and refuses to import releases signed by a key it was not built with.
4. With repo variable `FIRMWARE_KEY_SLOT` still `0` (or unset), release `leaflab/sensorboard` and promote it. Its new marker makes each board show **Needs approval to keep working**.
5. Owners approve the release on the board page. Confirm each board reports the new build and marker. A board that has not installed it will reject every later release.
6. Add the private key as secret `FIRMWARE_SIGNING_KEY_SLOT_1` on the `firmware-signing` Environment (`gh secret set FIRMWARE_SIGNING_KEY_SLOT_1 --env firmware-signing < /secure/path/prod_slot_1.pem`), set the repo variable `FIRMWARE_KEY_SLOT` to `1`, and release as usual.
7. Confirm the board installs that release. The old key stays trusted until a later rotation replaces its slot.

The release workflow fails before approval if the newest build ever promoted to prod, or the previous recorded build, does not trust the selected slot's key; and at signing if the secret does not match the slot's public key.

For a local build with a throwaway key: `--//firmware/network:prod_key_slot_1=//path/to:test_pub.pem`. Release builds use only the committed files.

---

## Code Structure

```
leaflab/sensorboard/
  sensorboard_main.cc   Generic setup()/loop() — never changes
  elegoo_config.cc      Elegoo board: ArduinoI2CBus + BH1750 at 0x23
  BUILD.bazel
```

The main loop and board config are intentionally separated. `sensorboard_main.cc` calls two functions that the linked config file provides:

```cpp
firmware::II2CBus& GetBus();
pw::span<firmware::ISensor* const> GetSensors();
```

This means adding a new board or sensor configuration never touches the main loop.

---

## Adding a Sensor to the Elegoo Config

**1. Implement the sensor** in `firmware/sensor/` (or use an existing one):

```cpp
// firmware/sensor/my_sensor.h
class MySensor final : public firmware::ISensor {
 public:
  MySensor(firmware::II2CBus& bus, uint8_t address, const char* name);
  pw::Status Init() override;
  firmware::SensorReading Read() override;
  const char* name()    const override;
  uint8_t address()     const override;
  firmware_SensorType type() const override;
  const char* unit()    const override;
};
```

See [`firmware/README.md`](../../firmware/README.md#adding-a-new-sensor) for the full pattern.

**2. Add a static instance to `elegoo_config.cc`:**

```cpp
#include "firmware/sensor/my_sensor.h"

static firmware::ArduinoI2CBus bus;
static firmware::BH1750Sensor  bh1750(bus, 0x23, "light",  millis);
static firmware::MySensor      my_sensor(bus, 0x48, "my_reading", millis);

static firmware::ISensor* const kSensors[] = {&bh1750, &my_sensor};
```

**3. Add the dep to `BUILD.bazel`:**

```python
esp32_firmware(
    name = "sensorboard",
    srcs = ["elegoo_config.cc"],
    deps = [
        ":sensorboard_main",
        "//firmware/i2c:arduino_i2c_bus",
        "//firmware/sensor:bh1750",
        "//firmware/sensor:my_sensor",   # ← add this
        "@arduino_esp32//:Wire",
    ],
)
```

The sensor will appear in the log on the next flash.

---

## Adding a New Board Config

Create a new config file and a new `esp32_firmware()` target. `sensorboard_main.cc` is unchanged.

**1. Create `my_board_config.cc`:**

```cpp
#include <Arduino.h>
#include "firmware/i2c/arduino_i2c_bus.h"
#include "firmware/sensor/bh1750.h"
#include "pw_span/span.h"

static firmware::ArduinoI2CBus bus;
static firmware::BH1750Sensor  bh1750(bus, 0x23, "light", millis);
static firmware::ISensor* const kSensors[] = {&bh1750};

firmware::II2CBus& GetBus() { return bus; }
pw::span<firmware::ISensor* const> GetSensors() {
    return pw::span<firmware::ISensor* const>(kSensors);
}
```

**2. Add a target to `BUILD.bazel`:**

```python
esp32_firmware(
    name = "sensorboard_my_board",
    srcs = ["my_board_config.cc"],
    deps = [
        ":sensorboard_main",
        "//firmware/i2c:arduino_i2c_bus",
        "//firmware/sensor:bh1750",
        "@arduino_esp32//:Wire",
    ],
)
```

**3. Flash:**

```bash
bazel run //leaflab/sensorboard:flash_my_board -- /dev/ttyUSB0
```

---

## Running Unit Tests

The sensor implementations are tested on the host — no hardware needed:

```bash
bazel test //firmware/sensor:bh1750_test
bazel test //firmware/sensor:thermistor_sensor_test
bazel test //firmware/...
```

These tests use `FakeI2CBus` to verify I2C transaction sequences and lux conversion without an actual sensor. See [`firmware/README.md`](../../firmware/README.md) for the test double API.
