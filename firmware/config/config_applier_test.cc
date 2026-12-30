// Unit tests for ConfigApplier.
//
// Legacy fixture groups (wrapper mode — pre-existing sensor spans):
//   DirectSensors      — sensors directly on root bus (no mux)
//   SingleMuxSensors   — sensors behind one TCA9548A
//   ChainedMuxSensors  — sensors behind two cascaded TCA9548As
//
// Factory fixture groups (dynamic mode — chip_type drives instantiation):
//   FactoryDirect  — sensors on root bus, no mux
//   FactoryMux     — mux buses created on demand from mux_path
//
//   bazel test //firmware/config:config_applier_test

#include "firmware/config/config_applier.h"

#include <cstring>
#include <string>

#include "firmware/i2c/fake_i2c_bus.h"
#include "firmware/proto/config.pb.h"
#include "firmware/proto/firmware.pb.h"
#include "firmware/sensor/mock_sensor.h"
#include "firmware/sensor/switchable_i2c_bus.h"
#include "pb_encode.h"
#include "pw_span/span.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

using testing::FakeSensor;

// ── Helpers ────────────────────────────────────────────────────────────────────

// Legacy (wrapper) mode helper — avoids most-vexing parse.
template <size_t N>
ConfigApplier MakeApplier(ISensor* (&arr)[N]) {
    return ConfigApplier(pw::span<ISensor* const>(
        reinterpret_cast<ISensor* const*>(arr), N));
}

static uint32_t FakeMillis() { return 0; }

// Adds chip_type to an existing SensorConfig without mux.
firmware_SensorConfig WithChipType(firmware_SensorConfig sc,
                                    firmware_ChipType ct) {
    sc.chip_type = ct;
    return sc;
}

// ── Config builder helpers ────────────────────────────────────────────────────

firmware_SensorConfig MakeSensorConfig(uint8_t i2c_addr, const char* name,
                                        bool enabled = true,
                                        uint32_t poll_ms = 0,
                                        firmware_SensorType type = firmware_SensorType_SENSOR_TYPE_UNKNOWN) {
    firmware_SensorConfig sc = firmware_SensorConfig_init_zero;
    sc.i2c_address = i2c_addr;
    sc.has_enabled = true;
    sc.enabled = enabled;
    sc.poll_interval_ms = poll_ms;
    sc.sensor_type = type;
    strncpy(sc.name, name, sizeof(sc.name) - 1);
    return sc;
}

firmware_SensorConfig MakeMuxSensorConfig(uint8_t mux_addr, uint8_t mux_ch,
                                           uint8_t i2c_addr, const char* name,
                                           bool enabled = true) {
    firmware_SensorConfig sc = MakeSensorConfig(i2c_addr, name, enabled);
    sc.mux_path_count = 1;
    sc.mux_path[0].mux_address = mux_addr;
    sc.mux_path[0].mux_channel = mux_ch;
    return sc;
}

firmware_SensorConfig MakeChainedMuxSensorConfig(
    uint8_t outer_addr, uint8_t outer_ch,
    uint8_t inner_addr, uint8_t inner_ch,
    uint8_t i2c_addr, const char* name,
    bool enabled = true) {
    firmware_SensorConfig sc = MakeSensorConfig(i2c_addr, name, enabled);
    sc.mux_path_count = 2;
    sc.mux_path[0].mux_address = outer_addr;
    sc.mux_path[0].mux_channel = outer_ch;
    sc.mux_path[1].mux_address = inner_addr;
    sc.mux_path[1].mux_channel = inner_ch;
    return sc;
}

firmware_DeviceConfig MakeDeviceConfig(uint64_t version) {
    firmware_DeviceConfig cfg = firmware_DeviceConfig_init_zero;
    cfg.version = version;
    strncpy(cfg.device_id, "leaflab-test", sizeof(cfg.device_id) - 1);
    return cfg;
}

// ── DirectSensors — no mux ────────────────────────────────────────────────────

class DirectSensorsTest : public ::testing::Test {
 protected:
    void SetUp() override {
        sensors[0] = &light;
        sensors[1] = &temp;
        sensors[2] = &humid;
    }

    FakeSensor light{"light",     0x23, 100.0f};
    FakeSensor temp {"board-temp",0x44, 22.5f};
    FakeSensor humid{"board-humi",0x45, 55.0f};
    ISensor* sensors[3];
};

TEST_F(DirectSensorsTest, DefaultsBeforeApply) {
    auto applier = MakeApplier(sensors);
    EXPECT_TRUE(applier.IsEnabled(0));
    EXPECT_TRUE(applier.IsEnabled(1));
    EXPECT_EQ(applier.PollIntervalMs(0), static_cast<uint32_t>(0));
}

TEST_F(DirectSensorsTest, NameOverrideApplied) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeSensorConfig(0x23, "canopy-light");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(light.name(), "canopy-light");
    EXPECT_STREQ(temp.name(),  "board-temp");  // unchanged
}

TEST_F(DirectSensorsTest, SensorDisabled) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeSensorConfig(0x44, "board-temp", /*enabled=*/false);

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_TRUE(applier.IsEnabled(0));   // light: not in config → enabled
    EXPECT_FALSE(applier.IsEnabled(1));  // temp: explicitly disabled
    EXPECT_TRUE(applier.IsEnabled(2));   // humid: not in config → enabled
}

TEST_F(DirectSensorsTest, PollIntervalApplied) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeSensorConfig(0x23, "light", true, /*poll_ms=*/30000);

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_EQ(applier.PollIntervalMs(0), static_cast<uint32_t>(30000));
    EXPECT_EQ(applier.PollIntervalMs(1), static_cast<uint32_t>(0));  // unchanged
}

TEST_F(DirectSensorsTest, WrongAddressDoesNotMatch) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeSensorConfig(0x99, "bogus");  // no sensor at 0x99

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(light.name(), "light");
    EXPECT_STREQ(temp.name(),  "board-temp");
    EXPECT_TRUE(applier.IsEnabled(0));
    EXPECT_TRUE(applier.IsEnabled(1));
}

TEST_F(DirectSensorsTest, EmptyNameDoesNotOverride) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeSensorConfig(0x23, "");  // empty name

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(light.name(), "light");  // unchanged
}

TEST_F(DirectSensorsTest, MultipleOverridesInOneConfig) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 3;
    cfg.sensors[0] = MakeSensorConfig(0x23, "renamed-light");
    cfg.sensors[1] = MakeSensorConfig(0x44, "renamed-temp", /*enabled=*/false);
    cfg.sensors[2] = MakeSensorConfig(0x45, "renamed-humi", true, /*poll_ms=*/10000);

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(light.name(), "renamed-light");
    EXPECT_STREQ(temp.name(),  "renamed-temp");
    EXPECT_STREQ(humid.name(), "renamed-humi");
    EXPECT_TRUE(applier.IsEnabled(0));
    EXPECT_FALSE(applier.IsEnabled(1));
    EXPECT_TRUE(applier.IsEnabled(2));
    EXPECT_EQ(applier.PollIntervalMs(2), static_cast<uint32_t>(10000));
}

TEST_F(DirectSensorsTest, ApplyResetsPreviousState) {
    auto applier = MakeApplier(sensors);

    // First apply — disable temp.
    auto cfg1 = MakeDeviceConfig(1);
    cfg1.sensors_count = 1;
    cfg1.sensors[0] = MakeSensorConfig(0x44, "temp", /*enabled=*/false);
    applier.Apply(cfg1);
    EXPECT_FALSE(applier.IsEnabled(1));

    // Second apply — config no longer disables temp.
    auto cfg2 = MakeDeviceConfig(2);
    cfg2.sensors_count = 0;
    applier.Apply(cfg2);
    EXPECT_TRUE(applier.IsEnabled(1));  // reset to default
}

// ── SharedAddressSensors — two virtual ISensors at the same I2C address ──────
//
// Models SHT3x: temperature and humidity share address 0x44 but have distinct
// SensorTypes. Without sensor_type discrimination, Apply() would apply the
// first matching SensorConfig entry to both sensors.

class SharedAddressSensorsTest : public ::testing::Test {
 protected:
    void SetUp() override {
        sensors[0] = &temp;
        sensors[1] = &humid;
    }

    FakeSensor temp {"sht3x-temp",  0x44, 22.0f,
                     pw::OkStatus(),
                     firmware_SensorType_SENSOR_TYPE_TEMPERATURE};
    FakeSensor humid{"sht3x-humid", 0x44, 60.0f,
                     pw::OkStatus(),
                     firmware_SensorType_SENSOR_TYPE_HUMIDITY};
    ISensor* sensors[2];
};

TEST_F(SharedAddressSensorsTest, TypeDiscriminatorTargetsTemperatureOnly) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeSensorConfig(0x44, "renamed-temp", true, 0,
                                      firmware_SensorType_SENSOR_TYPE_TEMPERATURE);

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(temp.name(),  "renamed-temp");
    EXPECT_STREQ(humid.name(), "sht3x-humid");  // unchanged
}

TEST_F(SharedAddressSensorsTest, TypeDiscriminatorTargetsHumidityOnly) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeSensorConfig(0x44, "renamed-humid", true, 0,
                                      firmware_SensorType_SENSOR_TYPE_HUMIDITY);

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(temp.name(),  "sht3x-temp");   // unchanged
    EXPECT_STREQ(humid.name(), "renamed-humid");
}

TEST_F(SharedAddressSensorsTest, UnknownTypeMatchesBothVirtualSensors) {
    // sensor_type = UNKNOWN is the legacy "match all at this address" path.
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeSensorConfig(0x44, "shared-name");  // UNKNOWN type

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    // The first matched sensor gets renamed; Apply() stops at first match per
    // config entry, so only temp is renamed.
    EXPECT_STREQ(temp.name(),  "shared-name");
}

TEST_F(SharedAddressSensorsTest, BothTargetedWithSeparateEntries) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = MakeSensorConfig(0x44, "plant-temp", true, 0,
                                      firmware_SensorType_SENSOR_TYPE_TEMPERATURE);
    cfg.sensors[1] = MakeSensorConfig(0x44, "plant-humid", true, 0,
                                      firmware_SensorType_SENSOR_TYPE_HUMIDITY);

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(temp.name(),  "plant-temp");
    EXPECT_STREQ(humid.name(), "plant-humid");
}

// ── SingleMuxSensors — one TCA9548A ──────────────────────────────────────────
//
// Layout: root bus → TCA9548A @ 0x70
//           channel 0: BH1750 @ 0x23
//           channel 5: SHT3x  @ 0x44

class SingleMuxSensorsTest : public ::testing::Test {
 protected:
    void SetUp() override {
        MuxHop ch0[] = {{0x70, 0}};
        MuxHop ch5[] = {{0x70, 5}};
        bh1750.set_mux_path(ch0);
        sht3x.set_mux_path(ch5);

        sensors[0] = &bh1750;
        sensors[1] = &sht3x;
    }

    FakeSensor bh1750{"max-light", 0x23, 800.0f};
    FakeSensor sht3x {"board-temp",0x44, 21.0f};
    ISensor* sensors[2];
};

TEST_F(SingleMuxSensorsTest, MatchByMuxPathAndAddress) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeMuxSensorConfig(0x70, 0, 0x23, "canopy");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "canopy");
    EXPECT_STREQ(sht3x.name(), "board-temp");  // not in config
}

TEST_F(SingleMuxSensorsTest, WrongChannelDoesNotMatch) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    // Correct address 0x23 but wrong channel (2 instead of 0).
    cfg.sensors[0] = MakeMuxSensorConfig(0x70, 2, 0x23, "wrong-channel");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "max-light");  // unchanged
}

TEST_F(SingleMuxSensorsTest, WrongMuxAddressDoesNotMatch) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    // Correct address + channel but wrong mux address.
    cfg.sensors[0] = MakeMuxSensorConfig(0x71, 0, 0x23, "wrong-mux");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "max-light");  // unchanged
}

TEST_F(SingleMuxSensorsTest, DirectConfigDoesNotMatchMuxSensor) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    // Config entry has no mux path (depth 0) but sensor has depth 1.
    cfg.sensors[0] = MakeSensorConfig(0x23, "no-mux-match");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "max-light");  // unchanged
}

TEST_F(SingleMuxSensorsTest, BothChannelsMatched) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = MakeMuxSensorConfig(0x70, 0, 0x23, "light-new");
    cfg.sensors[1] = MakeMuxSensorConfig(0x70, 5, 0x44, "temp-new",
                                          /*enabled=*/false);

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "light-new");
    EXPECT_STREQ(sht3x.name(),  "temp-new");
    EXPECT_TRUE(applier.IsEnabled(0));
    EXPECT_FALSE(applier.IsEnabled(1));
}

// ── ChainedMuxSensors — two cascaded TCA9548As ───────────────────────────────
//
// Layout:
//   root bus
//   └── TCA9548A @ 0x70, channel 3   (outer mux)
//       ├── TCA9548A @ 0x71, channel 1  (inner mux)
//       │   ├── BH1750  @ 0x23
//       │   └── CCS811  @ 0x5A
//       └── TCA9548A @ 0x71, channel 2
//           └── SHT3x   @ 0x44

class ChainedMuxSensorsTest : public ::testing::Test {
 protected:
    void SetUp() override {
        MuxHop path_bh1750[] = {{0x70, 3}, {0x71, 1}};
        MuxHop path_ccs811[] = {{0x70, 3}, {0x71, 1}};
        MuxHop path_sht3x[]  = {{0x70, 3}, {0x71, 2}};

        bh1750.set_mux_path(path_bh1750);
        ccs811.set_mux_path(path_ccs811);
        sht3x.set_mux_path(path_sht3x);

        sensors[0] = &bh1750;
        sensors[1] = &ccs811;
        sensors[2] = &sht3x;
    }

    FakeSensor bh1750{"deep-light", 0x23, 500.0f};
    FakeSensor ccs811{"deep-eco2",  0x5A, 420.0f};
    FakeSensor sht3x {"deep-temp",  0x44, 20.0f};
    ISensor* sensors[3];
};

TEST_F(ChainedMuxSensorsTest, FullPathMatchAppliesName) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = MakeChainedMuxSensorConfig(
        0x70, 3, 0x71, 1, 0x23, "canopy-deep-light");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "canopy-deep-light");
    EXPECT_STREQ(ccs811.name(), "deep-eco2");  // same path but different address
    EXPECT_STREQ(sht3x.name(),  "deep-temp");  // different inner channel
}

TEST_F(ChainedMuxSensorsTest, SameInnerMuxDifferentChannelDistinguished) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = MakeChainedMuxSensorConfig(
        0x70, 3, 0x71, 1, 0x23, "light-named");
    cfg.sensors[1] = MakeChainedMuxSensorConfig(
        0x70, 3, 0x71, 2, 0x44, "temp-named");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "light-named");
    EXPECT_STREQ(sht3x.name(),  "temp-named");
    EXPECT_STREQ(ccs811.name(), "deep-eco2");  // unchanged
}

TEST_F(ChainedMuxSensorsTest, ShallowConfigDoesNotMatchDeepSensor) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    // Only one hop — depth mismatch with our depth-2 sensors.
    cfg.sensors[0] = MakeMuxSensorConfig(0x70, 3, 0x23, "shallow-miss");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "deep-light");  // unchanged
}

TEST_F(ChainedMuxSensorsTest, WrongOuterHopDoesNotMatch) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    // Inner hop correct but outer mux channel wrong (4 vs 3).
    cfg.sensors[0] = MakeChainedMuxSensorConfig(
        0x70, 4, 0x71, 1, 0x23, "outer-wrong");

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "deep-light");  // unchanged
}

TEST_F(ChainedMuxSensorsTest, AllThreeSensorsConfigured) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 3;
    cfg.sensors[0] = MakeChainedMuxSensorConfig(
        0x70, 3, 0x71, 1, 0x23, "r-light");
    cfg.sensors[1] = MakeChainedMuxSensorConfig(
        0x70, 3, 0x71, 1, 0x5A, "r-eco2", /*enabled=*/false);
    cfg.sensors[2] = MakeChainedMuxSensorConfig(
        0x70, 3, 0x71, 2, 0x44, "r-temp");
    cfg.sensors[2].poll_interval_ms = 5000;

    auto applier = MakeApplier(sensors);
    applier.Apply(cfg);

    EXPECT_STREQ(bh1750.name(), "r-light");
    EXPECT_STREQ(ccs811.name(), "r-eco2");
    EXPECT_STREQ(sht3x.name(),  "r-temp");
    EXPECT_TRUE(applier.IsEnabled(0));
    EXPECT_FALSE(applier.IsEnabled(1));
    EXPECT_TRUE(applier.IsEnabled(2));
    EXPECT_EQ(applier.PollIntervalMs(2), static_cast<uint32_t>(5000));
}

// ── Factory mode — direct (no mux) ───────────────────────────────────────────
//
// ConfigApplier(root_bus, millis_fn) allocates sensor instances from chip_type.
// FakeI2CBus absorbs all I2C traffic so Init() succeeds without real hardware.

class FactoryDirectTest : public ::testing::Test {
 protected:
    firmware::testing::FakeI2CBus bus;
};

TEST_F(FactoryDirectTest, EmptyConfigProducesNoSensors) {
    ConfigApplier applier(&bus, FakeMillis);
    applier.Apply(MakeDeviceConfig(1));
    EXPECT_EQ(applier.sensors().size(), 0u);
}

TEST_F(FactoryDirectTest, UnknownChipTypeSkipped) {
    ConfigApplier applier(&bus, FakeMillis);
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = WithChipType(MakeSensorConfig(0x23, "skip-me"),
                                   firmware_ChipType_CHIP_TYPE_UNKNOWN);
    applier.Apply(cfg);
    EXPECT_EQ(applier.sensors().size(), 0u);
}

TEST_F(FactoryDirectTest, BH1750AllocatedWithName) {
    ConfigApplier applier(&bus, FakeMillis);
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = WithChipType(MakeSensorConfig(0x23, "canopy-light"),
                                   firmware_ChipType_CHIP_TYPE_BH1750);
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "canopy-light");
}

TEST_F(FactoryDirectTest, SHT3xTwoVirtualSensors) {
    ConfigApplier applier(&bus, FakeMillis);
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = WithChipType(
        MakeSensorConfig(0x44, "plant-temp", true, 0,
                         firmware_SensorType_SENSOR_TYPE_TEMPERATURE),
        firmware_ChipType_CHIP_TYPE_SHT3X);
    cfg.sensors[1] = WithChipType(
        MakeSensorConfig(0x44, "plant-humid", true, 0,
                         firmware_SensorType_SENSOR_TYPE_HUMIDITY),
        firmware_ChipType_CHIP_TYPE_SHT3X);
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 2u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "plant-temp");
    EXPECT_STREQ(applier.sensors()[1]->name(), "plant-humid");
}

TEST_F(FactoryDirectTest, CCS811TwoVirtualSensors) {
    ConfigApplier applier(&bus, FakeMillis);
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = WithChipType(
        MakeSensorConfig(0x5A, "room-eco2", true, 0,
                         firmware_SensorType_SENSOR_TYPE_ECO2),
        firmware_ChipType_CHIP_TYPE_CCS811);
    cfg.sensors[1] = WithChipType(
        MakeSensorConfig(0x5A, "room-tvoc", true, 0,
                         firmware_SensorType_SENSOR_TYPE_TVOC),
        firmware_ChipType_CHIP_TYPE_CCS811);
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 2u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "room-eco2");
    EXPECT_STREQ(applier.sensors()[1]->name(), "room-tvoc");
}

TEST_F(FactoryDirectTest, EnabledAndPollFromConfig) {
    ConfigApplier applier(&bus, FakeMillis);
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = WithChipType(
        MakeSensorConfig(0x23, "light", /*enabled=*/false, /*poll_ms=*/60000),
        firmware_ChipType_CHIP_TYPE_BH1750);
    applier.Apply(cfg);
    EXPECT_EQ(applier.sensors().size(), 0u);

    cfg.sensors[0].enabled = true;
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_TRUE(applier.IsEnabled(0));
    EXPECT_EQ(applier.PollIntervalMs(0), static_cast<uint32_t>(60000));
}

TEST_F(FactoryDirectTest, SecondApplyReplacesSensors) {
    ConfigApplier applier(&bus, FakeMillis);

    auto cfg1 = MakeDeviceConfig(1);
    cfg1.sensors_count = 1;
    cfg1.sensors[0] = WithChipType(MakeSensorConfig(0x23, "old-light"),
                                    firmware_ChipType_CHIP_TYPE_BH1750);
    applier.Apply(cfg1);
    ASSERT_EQ(applier.sensors().size(), 1u);

    // Second apply with different sensor.
    auto cfg2 = MakeDeviceConfig(2);
    cfg2.sensors_count = 1;
    cfg2.sensors[0] = WithChipType(MakeSensorConfig(0x44, "new-temp", true, 0,
                                                     firmware_SensorType_SENSOR_TYPE_TEMPERATURE),
                                    firmware_ChipType_CHIP_TYPE_SHT3X);
    applier.Apply(cfg2);
    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "new-temp");
}

// ── Factory mode — mux buses created on demand ───────────────────────────────

class FactoryMuxTest : public ::testing::Test {
 protected:
    firmware::testing::FakeI2CBus root_bus;
};

TEST_F(FactoryMuxTest, SingleHopMuxBusCreatedOnDemand) {
    ConfigApplier applier(&root_bus, FakeMillis);
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = WithChipType(MakeMuxSensorConfig(0x70, 3, 0x23, "mux-light"),
                                   firmware_ChipType_CHIP_TYPE_BH1750);
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "mux-light");
}

TEST_F(FactoryMuxTest, TwoSensorsOnDifferentChannelsSameMux) {
    ConfigApplier applier(&root_bus, FakeMillis);
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = WithChipType(MakeMuxSensorConfig(0x70, 0, 0x23, "ch0-light"),
                                   firmware_ChipType_CHIP_TYPE_BH1750);
    cfg.sensors[1] = WithChipType(MakeMuxSensorConfig(0x70, 5, 0x44, "ch5-temp", true),
                                   firmware_ChipType_CHIP_TYPE_SHT3X);
    cfg.sensors[1].sensor_type = firmware_SensorType_SENSOR_TYPE_TEMPERATURE;
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 2u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "ch0-light");
    EXPECT_STREQ(applier.sensors()[1]->name(), "ch5-temp");
}

TEST_F(FactoryMuxTest, CascadedTwoHopMux) {
    ConfigApplier applier(&root_bus, FakeMillis);
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 1;
    cfg.sensors[0] = WithChipType(
        MakeChainedMuxSensorConfig(0x70, 3, 0x71, 1, 0x23, "deep-light"),
        firmware_ChipType_CHIP_TYPE_BH1750);
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "deep-light");
}

TEST_F(FactoryMuxTest, MuxBusesResetBetweenApplies) {
    ConfigApplier applier(&root_bus, FakeMillis);

    auto cfg1 = MakeDeviceConfig(1);
    cfg1.sensors_count = 1;
    cfg1.sensors[0] = WithChipType(MakeMuxSensorConfig(0x70, 0, 0x23, "v1"),
                                    firmware_ChipType_CHIP_TYPE_BH1750);
    applier.Apply(cfg1);
    ASSERT_EQ(applier.sensors().size(), 1u);

    // Apply empty config — sensors and mux buses must be released.
    applier.Apply(MakeDeviceConfig(2));
    EXPECT_EQ(applier.sensors().size(), 0u);

    // Re-apply with the same topology — must work without pool exhaustion.
    applier.Apply(cfg1);
    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "v1");
}

// ── Factory mode — disabled entries and initialisation on apply ──────────────

uint32_t g_applyInitNowMs = 0;
uint32_t ApplyInitMillis() { return g_applyInitNowMs; }

// Longer than every driver's measurement time.
constexpr uint32_t kMeasurementDoneMs = 1500;

firmware_SensorConfig FactoryEntry(firmware_ChipType chip, uint8_t addr,
                                   const char* name,
                                   firmware_SensorType type =
                                       firmware_SensorType_SENSOR_TYPE_UNKNOWN,
                                   bool enabled = true) {
    return WithChipType(MakeSensorConfig(addr, name, enabled, 0, type), chip);
}

// One entry of every virtual sensor the factory can build, unnamed ones
// included, spread over the root bus and one- and two-hop mux paths.
firmware_DeviceConfig EveryChipConfig() {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 6;
    cfg.sensors[0] = FactoryEntry(firmware_ChipType_CHIP_TYPE_BH1750, 0x23, "");
    cfg.sensors[1] = FactoryEntry(firmware_ChipType_CHIP_TYPE_SHT3X, 0x44, "",
                                  firmware_SensorType_SENSOR_TYPE_TEMPERATURE);
    cfg.sensors[2] = FactoryEntry(firmware_ChipType_CHIP_TYPE_SHT3X, 0x44, "",
                                  firmware_SensorType_SENSOR_TYPE_HUMIDITY);
    cfg.sensors[3] = FactoryEntry(firmware_ChipType_CHIP_TYPE_CCS811, 0x5A, "",
                                  firmware_SensorType_SENSOR_TYPE_ECO2);
    cfg.sensors[4] = FactoryEntry(firmware_ChipType_CHIP_TYPE_CCS811, 0x5A,
                                  "room-tvoc",
                                  firmware_SensorType_SENSOR_TYPE_TVOC);
    cfg.sensors[5] = WithChipType(
        MakeChainedMuxSensorConfig(0x70, 3, 0x71, 1, 0x23, "deep-light"),
        firmware_ChipType_CHIP_TYPE_BH1750);
    for (pb_size_t i = 1; i < 5; ++i) {
        cfg.sensors[i].mux_path_count = 1;
        cfg.sensors[i].mux_path[0].mux_address = 0x70;
        cfg.sensors[i].mux_path[0].mux_channel = 2;
    }
    return cfg;
}

void SetEnabled(firmware_DeviceConfig& cfg, bool enabled) {
    for (pb_size_t i = 0; i < cfg.sensors_count; ++i) {
        cfg.sensors[i].enabled = enabled;
    }
}

// The manifest sensor list as it would go on the wire.
std::string EncodedManifest(const ConfigApplier& applier) {
    firmware_DeviceManifest manifest = firmware_DeviceManifest_init_zero;
    applier.FillManifest(&manifest);
    uint8_t buf[firmware_DeviceManifest_size];
    pb_ostream_t stream = pb_ostream_from_buffer(buf, sizeof(buf));
    if (!pb_encode(&stream, firmware_DeviceManifest_fields, &manifest)) {
        return "encode failed";
    }
    return std::string(reinterpret_cast<const char*>(buf),
                       stream.bytes_written);
}

class FactoryApplyInitTest : public ::testing::Test {
 protected:
    void SetUp() override {
        g_applyInitNowMs = 0;
        bus.fake.SetReadData(0x23, {0x00, 0x78});
        bus.fake.SetReadData(0x44, {0x66, 0x66, 0, 0x80, 0x00, 0});
        bus.fake.SetRegisterData(0x5A, 0x20, {0x81});  // hardware id
        bus.fake.SetRegisterData(0x5A, 0x00, {0x98});  // app mode, data ready
        bus.fake.SetRegisterData(0x5A, 0x02, {0x01, 0x90, 0x00, 0x07});
    }

    testing::SwitchableI2CBus bus;
    ConfigApplier applier{&bus, ApplyInitMillis};
};

TEST_F(FactoryApplyInitTest, DisabledEntriesGetNoSensorAndNoI2CTraffic) {
    auto cfg = EveryChipConfig();
    SetEnabled(cfg, false);
    applier.Apply(cfg);

    EXPECT_EQ(applier.sensors().size(), 0u);
    EXPECT_EQ(bus.fake.transaction_count(), 0);
}

TEST_F(FactoryApplyInitTest, DisabledEntryIsUntouchedNextToEnabledOnes) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = FactoryEntry(firmware_ChipType_CHIP_TYPE_BH1750, 0x23, "a");
    cfg.sensors[1] = FactoryEntry(
        firmware_ChipType_CHIP_TYPE_BH1750, 0x5C, "gone",
        firmware_SensorType_SENSOR_TYPE_UNKNOWN, /*enabled=*/false);
    applier.Apply(cfg);
    g_applyInitNowMs = kMeasurementDoneMs;
    for (ISensor* s : applier.sensors()) s->Read();

    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_STREQ(applier.sensors()[0]->name(), "a");
    EXPECT_GT(bus.fake.transaction_count(), 0);
    for (const auto& t : bus.fake.transactions()) {
        EXPECT_NE(t.address, 0x5C);
    }
}

TEST_F(FactoryApplyInitTest, ReEnablingBringsSensorsBack) {
    auto cfg = EveryChipConfig();
    SetEnabled(cfg, false);
    applier.Apply(cfg);

    SetEnabled(cfg, true);
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 6u);
    EXPECT_GT(bus.fake.transaction_count(), 0);
    g_applyInitNowMs = kMeasurementDoneMs;
    for (ISensor* s : applier.sensors()) EXPECT_TRUE(s->Read().valid);
}

TEST_F(FactoryApplyInitTest, ManifestIsTheSameEnabledOrDisabled) {
    auto cfg = EveryChipConfig();
    applier.Apply(cfg);
    const std::string enabled = EncodedManifest(applier);

    SetEnabled(cfg, false);
    applier.Apply(cfg);
    EXPECT_TRUE(EncodedManifest(applier) == enabled);

    // Mixed: disabled and live entries stay in config order.
    SetEnabled(cfg, true);
    cfg.sensors[1].enabled = false;
    cfg.sensors[4].enabled = false;
    applier.Apply(cfg);
    EXPECT_TRUE(EncodedManifest(applier) == enabled);

    firmware_DeviceManifest manifest = firmware_DeviceManifest_init_zero;
    applier.FillManifest(&manifest);
    EXPECT_EQ(manifest.sensors_count, 6);
}

TEST_F(FactoryApplyInitTest, FirstPollAfterApplyHasReadings) {
    applier.Apply(EveryChipConfig());
    ASSERT_EQ(applier.sensors().size(), 6u);

    g_applyInitNowMs = kMeasurementDoneMs;
    for (ISensor* s : applier.sensors()) EXPECT_TRUE(s->Read().valid);
}

TEST_F(FactoryApplyInitTest, InitFailureLeavesOthersWorkingAndIsRetried) {
    for (uint8_t failing : {0x23, 0x44, 0x5A}) {
        auto cfg = EveryChipConfig();
        cfg.sensors_count = 5;
        bus.fail_address = failing;
        g_applyInitNowMs = 0;
        applier.Apply(cfg);
        ASSERT_EQ(applier.sensors().size(), 5u);

        g_applyInitNowMs = kMeasurementDoneMs;
        for (ISensor* s : applier.sensors()) {
            EXPECT_EQ(s->Read().valid, s->address() != failing);
        }

        // The device answers again: a later poll initialises it.
        bus.fail_address = -1;
        for (int poll = 0; poll < 2; ++poll) {
            g_applyInitNowMs += kMeasurementDoneMs;
            for (ISensor* s : applier.sensors()) s->Read();
        }
        for (ISensor* s : applier.sensors()) EXPECT_TRUE(s->Read().valid);
    }
}

// The second sensor of a two-output chip is set up without the first.
TEST_F(FactoryApplyInitTest, HumidityOnlyIsInitialisedOnApply) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = FactoryEntry(firmware_ChipType_CHIP_TYPE_SHT3X, 0x44, "t",
                                  firmware_SensorType_SENSOR_TYPE_TEMPERATURE,
                                  /*enabled=*/false);
    cfg.sensors[1] = FactoryEntry(firmware_ChipType_CHIP_TYPE_SHT3X, 0x44, "h",
                                  firmware_SensorType_SENSOR_TYPE_HUMIDITY);
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_EQ(bus.fake.write_count(), 1);  // measurement trigger

    g_applyInitNowMs = kMeasurementDoneMs;
    EXPECT_TRUE(applier.sensors()[0]->Read().valid);
}

TEST_F(FactoryApplyInitTest, TvocOnlyIsInitialisedOnApply) {
    auto cfg = MakeDeviceConfig(1);
    cfg.sensors_count = 2;
    cfg.sensors[0] = FactoryEntry(firmware_ChipType_CHIP_TYPE_CCS811, 0x5A, "c",
                                  firmware_SensorType_SENSOR_TYPE_ECO2,
                                  /*enabled=*/false);
    cfg.sensors[1] = FactoryEntry(firmware_ChipType_CHIP_TYPE_CCS811, 0x5A, "v",
                                  firmware_SensorType_SENSOR_TYPE_TVOC);
    applier.Apply(cfg);
    ASSERT_EQ(applier.sensors().size(), 1u);
    EXPECT_EQ(bus.fake.write_count(), 2);  // app start, measurement mode

    g_applyInitNowMs = kMeasurementDoneMs;
    EXPECT_TRUE(applier.sensors()[0]->Read().valid);
}

}  // namespace
}  // namespace firmware
