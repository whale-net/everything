# leaflab/sensorboard — Agent Instructions

## What this is

Single ESP32 firmware binary that supports any I2C sensor topology. No sensors are compiled in — push a `DeviceConfig` proto via MQTT to declare what chips are wired. Config is persisted in NVS and reloaded on boot.

## Build

```
bazel build //leaflab/sensorboard:sensorboard_elf --config=esp32
```

## Flash

```
# 1. Pause the serial daemon (it holds the port)
# 2. Flash
bazel run //leaflab/sensorboard:flash --config=esp32 -- /dev/ttyUSB0
# 3. Resume daemon
```

Via MCP tools (preferred in agent sessions):
```
mcp__serial-mcp__serial_pause   → pause
bazel run //leaflab/sensorboard:flash --config=esp32 -- /dev/ttyUSB0
mcp__serial-mcp__serial_resume  → resume
```

### Dev flash — fast poll interval

Default publish cycle is 60 s. For dev/testing use 5 s:
```
bazel run //leaflab/sensorboard:flash --config=esp32 \
  --copt=-DSENSOR_POLL_INTERVAL_MS=5000 -- /dev/ttyUSB0
```

## Provision NVS credentials (one-time per device)

Wi-Fi credentials and an enrolment code are all a board needs:

```
bazel run //leaflab/sensorboard:provision -- /dev/ttyUSB0 \
  --wifi-ssid MySSID --wifi-pass MyPass --enrol-code ABC123
```

`--api-host` and the broker keys (`mqtt_host`, `mqtt_port`, `mqtt_tls`, positional `key=value`) are optional overrides; an omitted key falls back to the broker endpoint from `/v1/token`, then to the flashed build's compile-time defaults (prod: `api_host` `device.leaflab.whalenet.dev`, broker `rmq.whalenet.dev:40006` over TLS). `provision.py` cannot inspect a flashed binary's defaults, so it only reports the keys it was given. The on-device hotspot portal form (M7b, `//firmware/portal`) uses the same optional-override model.

Credentials survive firmware reflashes. Lost after `erase_flash`.

## Flash targets and the identity partition

Flash layout: 4 MB OTA table (`tools/firmware/esp32/partitions_ota_4MB.csv`): `ota_0`/`ota_1` 0x1E0000 each, `identity` at 0x3D0000 (0x20000). Images over 0x1E0000 fail the build.

- `:flash` — routine/recovery: bootloader, partition table, otadata, app. Never touches the identity partition (device credential, anti-rollback mark); `flash.py --protect` enforces it.
- `:flash_reenrol_from_scratch` — full-chip erase, then everything above plus a fresh identity image (random sticker SoftAP password, anti-rollback mark 0; no device key, the board generates it on enrolment). Prints the sticker password; erases NVS creds too, so re-run `:provision`.

```
bazel run //leaflab/sensorboard:flash_reenrol_from_scratch --config=esp32 -- /dev/ttyUSB0
```

## Push a sensor config

```
bash leaflab/scripts/push-config.sh <device_id> <scenario>
bash leaflab/scripts/push-config.sh leaflab-ccdba79f5fac single-light
bash leaflab/scripts/push-config.sh leaflab-ccdba79f5fac light-mux-ch6
```

Scenarios are JSON files in `leaflab/scripts/scenarios/`. Each entry needs `chipType` set (e.g. `CHIP_TYPE_BH1750`) or the factory mode will not instantiate the sensor.

## Validate

1. Check serial for config apply and sensor init:
   ```
   mcp__serial-mcp__serial_tail
   mcp__serial-mcp__serial_grep pattern="config.*applied|ERR|factory apply"
   ```

2. Confirm readings in DB:
   ```sql
   SELECT s.name, sr.value, s.unit, sr.recorded_at
   FROM sensor_reading sr
   JOIN sensor s ON sr.sensor_id = s.sensor_id
   JOIN board b ON s.board_id = b.board_id
   WHERE b.device_id = '<device_id>'
   ORDER BY sr.recorded_at DESC LIMIT 10;
   ```
   Use `mcp__leaflab-pg-tilt__execute_sql` for this.

3. Check device config ACK:
   ```
   mosquitto_sub -h localhost -p 1883 -u rabbit -P password \
     -t 'leaflab/<device_id>/config/ack' -v
   ```

## Dev OTA (no USB)

`bazel run //leaflab/sensorboard:dev_ota -- --board <device_id>` builds with a fresh build number, dev-signs, requests a presigned upload (`RequestDevUpload`), PUTs the image, calls `QueueDevOffer` (which nudges the board), then polls `GetBoardFirmwareStatus` and prints build + result. Board must have dev-update mode on. Env and flags: see README.md "Dev over-the-air update".

## Reset lifecycle

| Trigger | Effect |
|---------|--------|
| Power cycle / normal boot | Load NVS config → apply → connect |
| MQTT config push (`leaflab/<device_id>/config`) | Queued in callback, applied from `loop()` (I2C-safe) |
| MQTT command `"reset"` (`leaflab/<device_id>/command`) | Publish offline → soft restart (config preserved) |
| MQTT command `"factory_reset"` | Publish offline → erase NVS config → restart |
| MQTT command `"ota_check"` | Checks for a queued offer now, without reconnecting (used by `dev_ota`) |
| Every 3-4 minutes | Same check, for a missed command; see README.md "How a board finds an update" |
| MQTT command `"rotate_credential"` | Board generates a new device credential and switches to it; the old one is refused afterwards. No restart. Ignored while a new OTA image is unconfirmed |
| GPIO 0 (BOOT button, hold) | Soft restart (config preserved) |

Send a reset command:
```
mosquitto_pub -h localhost -p 1883 -u rabbit -P password \
  -t 'leaflab/<device_id>/command' -m 'reset'
```

## I2C hardware notes

- SDA = GPIO 21, SCL = GPIO 22
- TCA9548A mux default address: 0x70 (A0/A1/A2 all GND)
- BH1750 default address: 0x23 (ADDR pin low)
- If the I2C bus is stuck (no devices found on scanner): the slave device needs a full power cycle (not just MCU reset) to clear a mid-transaction state
- Sensor init is deferred to first Read() — a failed init at config-push time is retried automatically
- Config is queued in the MQTT callback and applied from `loop()` via `FirmwarePublisher::ProcessPending()`. This avoids I2C/WiFi contention that can cause `ESP_ERR_INVALID_STATE` when WiFi has just connected. Lazy sensor init at poll time handles any remaining transient failures.

## I2C scanner

```
bazel run //tools/firmware/esp32/i2c_scanner:flash --config=esp32 -- /dev/ttyUSB0
```

Use this to verify wiring before debugging firmware.

## Board pins (Elegoo ESP32)

| Role | GPIO |
|------|------|
| SDA  | 21   |
| SCL  | 22   |
| LED  | 2    |

## Device ID format

`leaflab-<mac>` where `<mac>` is the 6-byte eFuse base MAC with no separators.
Example: `leaflab-ccdba79f5fac` (MAC `cc:db:a7:9f:5f:ac`)
