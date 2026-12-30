// Host-side unit tests for BH1750Sensor using FakeI2CBus.
// No hardware required.

#include "firmware/sensor/bh1750.h"

#include "firmware/i2c/fake_i2c_bus.h"
#include "firmware/sensor/switchable_i2c_bus.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

// Controllable fake clock for timing tests.
static uint32_t g_fake_millis = 0;
static uint32_t FakeMillis() { return g_fake_millis; }

constexpr uint8_t kAddr = 0x23;

class BH1750Test : public ::testing::Test {
 protected:
  void SetUp() override { g_fake_millis = 0; }

  testing::FakeI2CBus bus;
  BH1750Sensor sensor{bus, kAddr, "light", FakeMillis};
};

// Init() sends power-on command then one-shot trigger command.
TEST_F(BH1750Test, InitSendsPowerOnAndTrigger) {
    pw::Status s = sensor.Init();
    EXPECT_TRUE(s.ok());

    // Two writes: power-on (0x01) and trigger (0x20).
    EXPECT_EQ(bus.write_count(), 2);
    const auto& txns = bus.transactions();
    EXPECT_EQ(txns[0].data[0], 0x01u);  // kCmdPowerOn
    EXPECT_EQ(txns[1].data[0], 0x20u);  // kCmdOneShot
}

// Read() before kMeasureTimeMs returns Invalid (measurement still integrating).
TEST_F(BH1750Test, ReadBeforeMeasurementTimeReturnsInvalid) {
    sensor.Init();
    bus.clear();

    g_fake_millis = 100;  // < 180 ms
    SensorReading r = sensor.Read();
    EXPECT_FALSE(r.valid);
    EXPECT_EQ(bus.read_count(), 0);  // no I2C read attempted
}

// Read() after kMeasureTimeMs reads 2 bytes and converts to lux.
TEST_F(BH1750Test, ReadAfterMeasurementTimeReturnsLux) {
    sensor.Init();
    bus.clear();

    // Raw value 0x1A00 = 6656; 6656 / 1.2 = 5546.67 lux
    bus.SetReadData(kAddr, {0x1A, 0x00});
    g_fake_millis = 200;  // > 180 ms

    SensorReading r = sensor.Read();
    EXPECT_TRUE(r.valid);
    EXPECT_GT(r.value, 5545.0f);
    EXPECT_LT(r.value, 5548.0f);
}

// After a successful Read(), the sensor re-arms (triggers a new measurement).
TEST_F(BH1750Test, ReadReArmsAfterRetrievingResult) {
    sensor.Init();
    bus.clear();

    bus.SetReadData(kAddr, {0x10, 0x00});
    g_fake_millis = 200;
    sensor.Read();

    // Should have issued one I2C read + one trigger write.
    EXPECT_EQ(bus.read_count(), 1);
    EXPECT_EQ(bus.write_count(), 1);
    const auto& txns = bus.transactions();
    EXPECT_EQ(txns.back().data[0], 0x20u);  // kCmdOneShot re-arm
}

// Init failure propagates as not-ok status.
TEST_F(BH1750Test, InitFailurePropagates) {
    bus.InjectError(pw::Status::Unavailable());
    pw::Status s = sensor.Init();
    EXPECT_FALSE(s.ok());
}

// Read() after Init failure returns Invalid.
TEST_F(BH1750Test, ReadAfterInitFailureReturnsInvalid) {
    bus.InjectError(pw::Status::Unavailable());
    sensor.Init();

    g_fake_millis = 200;
    EXPECT_FALSE(sensor.Read().valid);
}

class BH1750FailureTest : public ::testing::Test {
 protected:
  void SetUp() override {
      g_fake_millis = 0;
      bus.fake.SetReadData(kAddr, {0x10, 0x00});
  }

  // Advances past the measurement time, then polls.
  SensorReading Poll() {
      g_fake_millis += 200;
      return sensor.Read();
  }

  testing::SwitchableI2CBus bus;
  BH1750Sensor sensor{bus, kAddr, "light", FakeMillis};
};

TEST_F(BH1750FailureTest, FailedReadIsInvalidUntilNextGoodRead) {
    ASSERT_TRUE(sensor.Init().ok());
    const SensorReading first = Poll();
    ASSERT_TRUE(first.valid);

    bus.fail_reads = true;
    EXPECT_FALSE(Poll().valid);
    EXPECT_FALSE(sensor.Read().valid);  // between measurements

    bus.fail_reads = false;
    bus.fake.SetReadData(kAddr, {0x20, 0x00});
    const SensorReading next = Poll();
    EXPECT_TRUE(next.valid);
    EXPECT_GT(next.value, first.value);
}

TEST_F(BH1750FailureTest, DeadBusIsInvalidAndRecovers) {
    ASSERT_TRUE(sensor.Init().ok());
    ASSERT_TRUE(Poll().valid);

    bus.fail_reads = bus.fail_writes = true;
    for (int i = 0; i < 3; ++i) EXPECT_FALSE(Poll().valid);

    bus.fail_reads = bus.fail_writes = false;
    bus.fake.clear();
    EXPECT_FALSE(Poll().valid);  // re-triggers; nothing was pending to read
    EXPECT_EQ(bus.fake.read_count(), 0);
    EXPECT_TRUE(Poll().valid);
}

TEST_F(BH1750FailureTest, FailedTriggerInvalidatesLaterPolls) {
    ASSERT_TRUE(sensor.Init().ok());
    bus.fail_writes = true;
    EXPECT_TRUE(Poll().valid);  // the pending measurement is still good
    EXPECT_FALSE(sensor.Read().valid);
    bus.fake.clear();
    EXPECT_FALSE(Poll().valid);
    EXPECT_EQ(bus.fake.read_count(), 0);  // result register holds old data

    bus.fail_writes = false;
    EXPECT_FALSE(Poll().valid);
    EXPECT_TRUE(Poll().valid);
}

TEST_F(BH1750FailureTest, FailedInitIsRetried) {
    bus.fail_writes = true;
    EXPECT_FALSE(sensor.Init().ok());
    EXPECT_FALSE(Poll().valid);

    bus.fail_writes = false;
    Poll();  // initialises
    EXPECT_TRUE(Poll().valid);
}

}  // namespace
}  // namespace firmware
