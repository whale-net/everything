// ConfigApplier — factory + legacy sensor config application.

#include "firmware/config/config_applier.h"

#include <cstring>

#include "pw_log/log.h"

namespace firmware {

namespace {

bool FitsInUint8(uint32_t v) { return v <= 0xFFu; }

// What the driver built for a config entry reports about itself.
struct SensorKind {
  firmware_SensorType type;
  SensorUnit          unit;
  const char*         chip_model;
  const char*         default_name;
};

SensorKind KindOf(const firmware_SensorConfig& sc) {
  switch (sc.chip_type) {
    case firmware_ChipType_CHIP_TYPE_SHT3X:
      if (sc.sensor_type == firmware_SensorType_SENSOR_TYPE_HUMIDITY) {
        return {firmware_SensorType_SENSOR_TYPE_HUMIDITY,
                SensorUnit::kRelativeHumidity, "SHT3x", "humidity"};
      }
      return {firmware_SensorType_SENSOR_TYPE_TEMPERATURE, SensorUnit::kCelsius,
              "SHT3x", "temp"};
    case firmware_ChipType_CHIP_TYPE_CCS811:
      if (sc.sensor_type == firmware_SensorType_SENSOR_TYPE_TVOC) {
        return {firmware_SensorType_SENSOR_TYPE_TVOC, SensorUnit::kPPB,
                "CCS811", "tvoc"};
      }
      return {firmware_SensorType_SENSOR_TYPE_ECO2, SensorUnit::kPPM, "CCS811",
              "eco2"};
    default:
      return {firmware_SensorType_SENSOR_TYPE_ILLUMINANCE, SensorUnit::kLux,
              "BH1750", "light"};
  }
}

bool KnownChip(firmware_ChipType chip) {
  return chip == firmware_ChipType_CHIP_TYPE_BH1750 ||
         chip == firmware_ChipType_CHIP_TYPE_SHT3X ||
         chip == firmware_ChipType_CHIP_TYPE_CCS811;
}

void Describe(const char* name, firmware_SensorType type, SensorUnit unit,
              uint8_t address, uint8_t mux_address, uint8_t mux_channel,
              const char* chip_model, firmware_SensorDescriptor& desc) {
  desc = firmware_SensorDescriptor_init_zero;
  strncpy(desc.name, name, sizeof(desc.name) - 1);
  desc.type = type;
  strncpy(desc.unit, UnitString(unit), sizeof(desc.unit) - 1);
  desc.i2c_address = address;
  desc.mux_address = mux_address;
  desc.mux_channel = mux_channel;
  strncpy(desc.chip_model, chip_model, sizeof(desc.chip_model) - 1);
}

void Describe(const ISensor& s, firmware_SensorDescriptor& desc) {
  Describe(s.name(), s.type(), s.unit(), s.address(), s.mux_address(),
           s.mux_channel(), s.chip_model(), desc);
}

}  // namespace

// ── Constructors ──────────────────────────────────────────────────────────────

ConfigApplier::ConfigApplier(II2CBus* root_bus, uint32_t (*millis_fn)())
    : factory_mode_(true),
      root_bus_(root_bus),
      millis_fn_(millis_fn),
      active_count_(0) {
  for (size_t i = 0; i < kMaxSensors; ++i) {
    enabled_[i] = true;
    poll_ms_[i] = 0;
  }
}

ConfigApplier::ConfigApplier(pw::span<ISensor* const> sensors)
    : factory_mode_(false), legacy_sensors_(sensors) {
  for (size_t i = 0; i < kMaxSensors; ++i) {
    enabled_[i] = true;
    poll_ms_[i] = 0;
  }
}

// ── Public API ────────────────────────────────────────────────────────────────

void ConfigApplier::Apply(const firmware_DeviceConfig& cfg) {
  if (factory_mode_) {
    ApplyFactory(cfg);
  } else {
    ApplyLegacy(cfg);
  }
}

bool ConfigApplier::IsEnabled(size_t index) const {
  if (index >= kMaxSensors) return true;
  return enabled_[index];
}

uint32_t ConfigApplier::PollIntervalMs(size_t index) const {
  if (index >= kMaxSensors) return 0;
  return poll_ms_[index];
}

void ConfigApplier::FillManifest(firmware_DeviceManifest* manifest) const {
  constexpr size_t kCapacity =
      sizeof(manifest->sensors) / sizeof(manifest->sensors[0]);
  size_t n = 0;
  if (factory_mode_) {
    for (size_t i = 0; i < manifest_count_ && n < kCapacity; ++i) {
      const ManifestEntry& e = manifest_entries_[i];
      if (e.live) {
        Describe(*e.live, manifest->sensors[n++]);
      } else {
        manifest->sensors[n++] = e.disabled;
      }
    }
  } else {
    for (size_t i = 0; i < legacy_sensors_.size() && n < kCapacity; ++i) {
      Describe(*legacy_sensors_[i], manifest->sensors[n++]);
    }
  }
  manifest->sensors_count = static_cast<pb_size_t>(n);
}

// ── Factory path ──────────────────────────────────────────────────────────────

// Walk mux_path, finding or creating a TCA9548ABus for each hop.
// Returns the bus the sensor should be addressed on (root for empty path).
II2CBus* ConfigApplier::FindBus(const firmware_SensorConfig& sc) {
  II2CBus* current = root_bus_;
  for (pb_size_t i = 0; i < sc.mux_path_count; ++i) {
    if (!FitsInUint8(sc.mux_path[i].mux_address)) return nullptr;
    if (!FitsInUint8(sc.mux_path[i].mux_channel)) return nullptr;
    auto addr = static_cast<uint8_t>(sc.mux_path[i].mux_address);
    auto chan  = static_cast<uint8_t>(sc.mux_path[i].mux_channel);
    MuxBusEntry* entry = mux_bus_pool_.FindIf([&](MuxBusEntry* e) {
      return e->parent == current && e->addr == addr && e->channel == chan;
    });
    if (!entry) {
      entry = mux_bus_pool_.Alloc(*current, addr, chan);
      if (!entry) {
        PW_LOG_WARN("ConfigApplier: mux bus pool exhausted");
        return nullptr;
      }
    }
    current = &entry->bus;
  }
  return current;
}

// Returns true when (i2c_address, mux_depth, mux_hops) of an already-allocated
// compound device (SHT3x/CCS811) matches a config entry.  Used to find the
// shared device instance for the second virtual sensor.

void ConfigApplier::AddSensor(ISensor* s, const firmware_SensorConfig& sc) {
  if (!s || active_count_ >= kMaxSensors) return;
  active_sensors_[active_count_] = s;
  poll_ms_[active_count_]  = sc.poll_interval_ms;
  ++active_count_;
  if (manifest_count_ < kMaxSensors) {
    manifest_entries_[manifest_count_++].live = s;
  }
}

void ConfigApplier::AddDisabled(const firmware_SensorConfig& sc) {
  if (manifest_count_ >= kMaxSensors) return;
  uint8_t mux_address = 0;
  uint8_t mux_channel = 0;
  for (pb_size_t i = 0; i < sc.mux_path_count; ++i) {
    if (!FitsInUint8(sc.mux_path[i].mux_address)) return;
    if (!FitsInUint8(sc.mux_path[i].mux_channel)) return;
    mux_address = static_cast<uint8_t>(sc.mux_path[i].mux_address);
    mux_channel = static_cast<uint8_t>(sc.mux_path[i].mux_channel);
  }
  const SensorKind kind = KindOf(sc);
  ManifestEntry& e = manifest_entries_[manifest_count_++];
  e.live = nullptr;
  Describe(sc.name[0] != '\0' ? sc.name : kind.default_name, kind.type,
           kind.unit, static_cast<uint8_t>(sc.i2c_address), mux_address,
           mux_channel, kind.chip_model, e.disabled);
}

void ConfigApplier::ApplyFactory(const firmware_DeviceConfig& cfg) {
  // Destroy all previously-allocated sensors, devices, and mux buses.
  bh1750_pool_.Reset();
  sht3x_temp_pool_.Reset();
  sht3x_humi_pool_.Reset();
  sht3x_dev_pool_.Reset();   // device after virtuals (owns shared state)
  ccs811_eco2_pool_.Reset();
  ccs811_tvoc_pool_.Reset();
  ccs811_dev_pool_.Reset();
  mux_bus_pool_.Reset();
  active_count_ = 0;
  manifest_count_ = 0;

  for (size_t i = 0; i < kMaxSensors; ++i) {
    enabled_[i] = true;
    poll_ms_[i] = 0;
  }

  for (pb_size_t c = 0; c < cfg.sensors_count; ++c) {
    const firmware_SensorConfig& sc = cfg.sensors[c];

    if (sc.chip_type == firmware_ChipType_CHIP_TYPE_UNKNOWN) continue;
    if (!FitsInUint8(sc.i2c_address) || sc.i2c_address == 0) continue;

    if (sc.has_enabled && !sc.enabled) {
      if (KnownChip(sc.chip_type)) AddDisabled(sc);
      continue;
    }

    II2CBus* bus = FindBus(sc);
    if (!bus) {
      PW_LOG_WARN("ConfigApplier: no bus endpoint for sensor at 0x%02x mux_path_count=%d",
                  sc.i2c_address, (int)sc.mux_path_count);
      continue;
    }

    const char* name =
        sc.name[0] != '\0' ? sc.name : KindOf(sc).default_name;
    auto addr = static_cast<uint8_t>(sc.i2c_address);

    switch (sc.chip_type) {
      case firmware_ChipType_CHIP_TYPE_BH1750: {
        auto* s = bh1750_pool_.Alloc(*bus, addr, name, millis_fn_);
        if (!s) { PW_LOG_WARN("ConfigApplier: BH1750 pool exhausted"); break; }
        // A failed Init() is logged by the driver and retried on later reads.
        s->Init().IgnoreError();
        AddSensor(s, sc);
        break;
      }

      case firmware_ChipType_CHIP_TYPE_SHT3X: {
        SHT3xDevice* dev = sht3x_dev_pool_.FindIf([&](SHT3xDevice* d) {
          return DevicePathsMatch(d->address(), d->mux_depth(),
                                  [&](size_t i) { return d->mux_hop_at(i); }, sc);
        });
        if (!dev) {
          dev = sht3x_dev_pool_.Alloc(*bus, addr, millis_fn_);
          if (!dev) { PW_LOG_WARN("ConfigApplier: SHT3x device pool exhausted"); break; }
          // Initialised here, not per wrapper: either one may be disabled.
          dev->Init().IgnoreError();
        }
        if (sc.sensor_type == firmware_SensorType_SENSOR_TYPE_HUMIDITY) {
          auto* s = sht3x_humi_pool_.Alloc(*dev, name);
          if (!s) { PW_LOG_WARN("ConfigApplier: SHT3x humidity pool exhausted"); break; }
          AddSensor(s, sc);
        } else {
          auto* s = sht3x_temp_pool_.Alloc(*dev, name);
          if (!s) { PW_LOG_WARN("ConfigApplier: SHT3x temperature pool exhausted"); break; }
          AddSensor(s, sc);
        }
        break;
      }

      case firmware_ChipType_CHIP_TYPE_CCS811: {
        CCS811Device* dev = ccs811_dev_pool_.FindIf([&](CCS811Device* d) {
          return DevicePathsMatch(d->address(), d->mux_depth(),
                                  [&](size_t i) { return d->mux_hop_at(i); }, sc);
        });
        if (!dev) {
          dev = ccs811_dev_pool_.Alloc(*bus, addr, millis_fn_);
          if (!dev) { PW_LOG_WARN("ConfigApplier: CCS811 device pool exhausted"); break; }
          // Initialised here, not per wrapper: either one may be disabled.
          dev->Init().IgnoreError();
        }
        if (sc.sensor_type == firmware_SensorType_SENSOR_TYPE_TVOC) {
          auto* s = ccs811_tvoc_pool_.Alloc(*dev, name);
          if (!s) { PW_LOG_WARN("ConfigApplier: CCS811 TVOC pool exhausted"); break; }
          AddSensor(s, sc);
        } else {
          auto* s = ccs811_eco2_pool_.Alloc(*dev, name);
          if (!s) { PW_LOG_WARN("ConfigApplier: CCS811 eCO2 pool exhausted"); break; }
          AddSensor(s, sc);
        }
        break;
      }

      case firmware_ChipType_CHIP_TYPE_UNKNOWN:
        break;
    }
  }

  PW_LOG_INFO("ConfigApplier: factory apply complete, %zu sensors active, "
              "%zu disabled", active_count_, manifest_count_ - active_count_);
}

// ── Legacy path ───────────────────────────────────────────────────────────────

bool ConfigApplier::PathsMatch(const ISensor* s,
                               const firmware_SensorConfig& sc) const {
  if (!FitsInUint8(sc.i2c_address)) return false;
  if (s->address() != static_cast<uint8_t>(sc.i2c_address)) return false;
  if (s->mux_depth() != static_cast<size_t>(sc.mux_path_count)) return false;
  for (size_t i = 0; i < s->mux_depth(); ++i) {
    if (!FitsInUint8(sc.mux_path[i].mux_address)) return false;
    if (!FitsInUint8(sc.mux_path[i].mux_channel)) return false;
    MuxHop hop = s->mux_hop(i);
    if (hop.address != static_cast<uint8_t>(sc.mux_path[i].mux_address))
      return false;
    if (hop.channel != static_cast<uint8_t>(sc.mux_path[i].mux_channel))
      return false;
  }
  if (sc.sensor_type != firmware_SensorType_SENSOR_TYPE_UNKNOWN &&
      sc.sensor_type != s->type()) {
    return false;
  }
  return true;
}

void ConfigApplier::ApplyLegacy(const firmware_DeviceConfig& cfg) {
  for (size_t i = 0; i < kMaxSensors; ++i) {
    enabled_[i] = true;
    poll_ms_[i] = 0;
  }
  for (pb_size_t c = 0; c < cfg.sensors_count; ++c) {
    const firmware_SensorConfig& sc = cfg.sensors[c];
    for (size_t i = 0; i < legacy_sensors_.size() && i < kMaxSensors; ++i) {
      if (!PathsMatch(legacy_sensors_[i], sc)) continue;
      if (sc.name[0] != '\0') legacy_sensors_[i]->SetName(sc.name);
      if (sc.has_enabled) enabled_[i] = sc.enabled;
      poll_ms_[i] = sc.poll_interval_ms;
      break;
    }
  }
}

}  // namespace firmware
