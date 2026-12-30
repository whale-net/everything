# LeafLab MQTT Protocol

## Broker

Configured per-device via NVS provisioning:

```
bazel run //leaflab/sensorboard:provision -- /dev/ttyUSB0 \
  wifi_ssid=MySSID wifi_pass=MyPass mqtt_host=192.168.1.42 mqtt_port=1883
```

## Emulator

`leaflab/emulator` implements this contract on the device side for local
dev (see [`emulator/README.md`](emulator/README.md)) — update it alongside
any change to this contract, or it will silently diverge from real
firmware.

## Topic Structure

```
leaflab/<device_id>/status              plain string   "online" / "offline"
leaflab/<device_id>/manifest            proto          DeviceManifest  (retained)
leaflab/<device_id>/sensor/<name>       proto          SensorReading
leaflab/<device_id>/config              proto          DeviceConfig    (server → device)
leaflab/<device_id>/config/ack          proto          DeviceConfigAck (device → server)
leaflab/<device_id>/firmware/report     proto          FirmwareReport  (device → server, non-retained)
leaflab/<device_id>/command             plain string   see Commands    (server/operator → device)
```

`<device_id>` is derived from the ESP32 eFuse base MAC at boot, formatted as
`leaflab-<12 hex chars>` (e.g. `leaflab-a4cf12ab34cd`). It is stable across
firmware reflashes and unique per chip.

`<name>` in sensor topics is the sensor's logical name from the board config or
overridden by a pushed `DeviceConfig`. Names must be unique per device.

## Commands

| Payload | Effect |
|---------|--------|
| `reset` | Soft restart, config preserved |
| `factory_reset` | Clear stored config, restart |
| `ota_check` | Check for a firmware offer now (not retained; the board also checks every 3-4 minutes) |
| `rotate_credential` | Replace the board's device credential (see `sensorboard/README.md`) |

## Protobuf Schema

Source files: `firmware/proto/firmware.proto`, `firmware/proto/config.proto`

### `DeviceManifest` — published retained on connect and after config apply

Describes all sensors configured on the board. Firmware lists disabled sensors
too, though it does not set them up or publish readings for them.

```proto
message DeviceManifest {
  string device_id = 1;
  repeated SensorDescriptor sensors = 2;
}

message SensorDescriptor {
  string     name        = 1;
  SensorType type        = 2;
  string     unit        = 3;
  uint32     i2c_address = 4;  // 0 if unknown (legacy)
  uint32     mux_address = 5;  // outermost mux; 0 if direct on root bus
  uint32     mux_channel = 6;
  string     chip_model  = 7;  // e.g. "BH1750", "SHT3x"
}
```

### `SensorReading` — published each loop while connected

```proto
message SensorReading {
  float  value     = 1;
  uint32 uptime_ms = 2;
}
```

### `FirmwareReport` — published on every broker connect

Additive: older boards never publish it and consumers ignore unknown fields.

```proto
message FirmwareReport {
  uint64       running_build       = 1;
  string       hardware_target     = 2;
  string       trust_anchor_marker = 3;
  uint64       anti_rollback_mark  = 4;
  bool         dev_ota             = 5;
  UpdateResult last_update_result  = 6;  // NONE|APPLIED|REJECTED|DOWNLOAD_FAILED|ROLLED_BACK
  string       update_reason       = 7;
  bytes        config_hash         = 8;  // SHA-256 of applied DeviceConfig (deterministic proto encoding); empty = none
  string       mqtt_username       = 9;  // broker login used; own per-board vs shared user
}
```

The processor stores it in `board_firmware_report`. If a change is unsent, or
`config_hash` differs from the hash of the newest config the board has not
rejected, the processor composes what LeafLab wants of the board. If that
matches the newest config it re-publishes it (same version); otherwise it
publishes a new version to `leaflab/<device_id>/config`.

### `DeviceConfig` — pushed server → device

Overrides logical configuration for sensors matched by hardware address.

```proto
message DeviceConfig {
  string device_id              = 1;
  uint64 version                = 2;  // monotonic; device rejects version <= current
  repeated SensorConfig sensors = 3;
}

message SensorConfig {
  repeated MuxHop mux_path    = 1;  // empty = sensor directly on root bus
  uint32 i2c_address          = 2;
  string name                 = 3;  // overrides compile-time name in manifest + topics
  bool   enabled              = 4;
  uint32 poll_interval_ms     = 5;  // 0 = use device default
  uint32 region_id            = 7;  // assigned by server; ignored by firmware
}

message MuxHop {
  uint32 mux_address = 1;
  uint32 mux_channel = 2;
}
```

### `DeviceConfigAck` — published device → server after apply

```proto
message DeviceConfigAck {
  string device_id       = 1;
  uint64 applied_version = 2;
  bool   accepted        = 3;
  string reason          = 4;  // rejection reason when accepted=false
}
```

## Config Flow

1. Server pushes `DeviceConfig` to `leaflab/<device_id>/config`
2. Device validates version (rejects if version ≤ current), matches entries to sensors by `(mux_path, i2c_address)`, applies name/enabled/poll overrides, saves to NVS
3. Device re-publishes `DeviceManifest` with updated names
4. Device publishes `DeviceConfigAck` with `accepted=true`

On rejection: ack published with `accepted=false` and a reason string; NVS unchanged.

Config persists across reboots. On boot the device loads stored config before connecting to MQTT.

## LWT (Last Will and Testament)

Set at connect time: if the device disconnects unexpectedly the broker
publishes `"offline"` to `leaflab/<device_id>/status` automatically.
On clean connect the device publishes `"online"` to the same topic.

## RabbitMQ Routing

The MQTT plugin routes `leaflab/#` to the `amq.topic` exchange, replacing
`/` with `.` in routing keys. The Go processor binds `leaflab.#` and switches
on routing key parts:

| Pattern | Handler |
|---------|---------|
| `leaflab.<device>.manifest` | decode `DeviceManifest`, upsert board + sensors |
| `leaflab.<device>.sensor.<name>` | decode `SensorReading`, write to TimescaleDB |
| `leaflab.<device>.config` | decode `DeviceConfig`, persist JSONB to `device_config` |
| `leaflab.<device>.config.ack` | decode `DeviceConfigAck`, mark accepted, update config version cache (placement is never written from the ack — `PlaceSensor` is the sole placement writer) |

## Config versions

A board rejects any `DeviceConfig.version` at or below the one in its flash,
with ack reason `stale_version`. The ack carries only the rejected version, so
LeafLab cannot read what the board holds.

- A version is the database clock in Unix milliseconds, raised to one above the
  board's highest recorded version if that is larger. This clears any
  counted-up version, including after a database reset or a move between
  environments, without a round trip. Versions are increasing, not consecutive.
- Version 0 is never published (`configcompose.EncodeForBoard` refuses it).
- On `stale_version` for the board's newest config (ignoring newer ones it
  rejected for their content), the processor composes the
  wanted config again and publishes it under a new version at least 1 minute,
  then 1 hour, 1 day, 30 days and 10 years above the rejected one. Owner changes
  stay open; the answer rejects a number, not a change.
- Re-issues stop, with one `ERROR` log, at the sixth `stale_version` in 10
  minutes since the board's last accepted config. That is at most 5 re-issues,
  or 6 if the first rejected version had been accepted before (its rejection is
  not counted). A later reconnect or push starts again from there.

## Corrective config push (FR9 / NFR4)

`leaflab-processor` is a **second publisher** on `leaflab.<device>.config`,
alongside `leaflab-api`'s `PushDeviceConfig` — both publish the same
`DeviceConfig` message shape to the same exchange/routing key, and both
allocate versions through `desiredstate.InsertConfig` (see "Config versions")
so they can never collide on one `device_config.version` for a board.

**Trigger.** Handling an incoming `manifest` (`handleManifest`), the
processor compares each sensor's device-reported name against the name the
DB held for that sensor immediately before this manifest's own writes (the
processor's own `sensor`/`sensor_name_history` state — no query to
`leaflab-api`). A difference means the device's self-reported name has
drifted from an owner-authorized rename (FR4) or a prior config push (FR8)
that the device hasn't actually persisted to NVS. The processor then
composes the board's full desired sensor list — via the same
`leaflab/configcompose.Compose` function `PushDeviceConfig` uses, so the
owner's open changes are carried — and, unless a config with that content is
still unanswered, publishes it as a corrective
`DeviceConfig`, entirely within its own process (no RPC to `leaflab-api`;
see `ARCHITECTURE.md`'s FR9 carve-out).

**NFR4 storm guards**, both backed by Postgres columns on `sensor`
(`corrective_push_attempts`, `corrective_push_outstanding_version`), never
in-memory (the processor is `replicas=1` and restart-prone):

- **Concurrent guard.** While a corrective push for a sensor is outstanding
  (issued, not yet acked), a subsequent manifest reporting the same stale
  name does not trigger a second one. Handling `config.ack` clears the
  outstanding marker (on both accept and reject) without touching the
  attempt counter.
- **Sequential/reconnect-storm guard.** After 3 consecutive
  acked-but-unconverged reconnect-triggered round trips for a sensor, the
  processor stops auto-issuing corrective pushes for it — logging WARNING
  on each of the first two failed attempts and ERROR on the third (giving
  up; log-only, no alert route). Only a fresh FR4 rename or an explicit FR8
  push for that sensor resets the counter.
