// Host-side unit tests for SHT3x failure and recovery.

#include "firmware/sensor/sht3x.h"

#include "firmware/sensor/switchable_i2c_bus.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

static uint32_t g_sht3x_millis = 0;
static uint32_t Sht3xMillis() { return g_sht3x_millis; }

constexpr uint8_t kSht3xAddr = 0x44;

class SHT3xTest : public ::testing::Test {
 protected:
  void SetUp() override {
      g_sht3x_millis = 0;
      SetRaw(0x66);
  }

  void SetRaw(uint8_t msb) {
      bus.fake.SetReadData(kSht3xAddr, {msb, 0, 0, msb, 0, 0});
  }

  // Advances past the measurement time, then polls both wrappers.
  void Poll() {
      g_sht3x_millis += 50;
      t = temp.Read();
      h = humi.Read();
  }

  void ExpectBoth(bool valid) {
      EXPECT_EQ(t.valid, valid);
      EXPECT_EQ(h.valid, valid);
  }

  testing::SwitchableI2CBus bus;
  SHT3xDevice dev{bus, kSht3xAddr, Sht3xMillis};
  SHT3xTemperature temp{dev, "temp"};
  SHT3xHumidity humi{dev, "humidity"};
  SensorReading t = SensorReading::Invalid();
  SensorReading h = SensorReading::Invalid();
};

TEST_F(SHT3xTest, FailedReadIsInvalidUntilNextGoodRead) {
    ASSERT_TRUE(temp.Init().ok());
    Poll();
    ExpectBoth(true);
    const float first = t.value;

    bus.fail_reads = true;
    Poll();
    ExpectBoth(false);
    // Polls between measurements must not fall back to the old value.
    EXPECT_FALSE(temp.Read().valid);
    EXPECT_FALSE(humi.Read().valid);

    bus.fail_reads = false;
    SetRaw(0x80);
    Poll();
    ExpectBoth(true);
    EXPECT_GT(t.value, first);
}

TEST_F(SHT3xTest, DeadBusIsInvalidAndRecovers) {
    ASSERT_TRUE(temp.Init().ok());
    Poll();
    ExpectBoth(true);

    bus.fail_reads = bus.fail_writes = true;
    for (int i = 0; i < 3; ++i) {
        Poll();
        ExpectBoth(false);
    }

    bus.fail_reads = bus.fail_writes = false;
    bus.fake.clear();
    Poll();  // re-triggers; nothing was pending to read
    ExpectBoth(false);
    EXPECT_EQ(bus.fake.read_count(), 0);
    Poll();
    ExpectBoth(true);
}

TEST_F(SHT3xTest, FailedTriggerIsNotFollowedByARead) {
    ASSERT_TRUE(temp.Init().ok());
    Poll();
    bus.fail_writes = true;
    Poll();  // collects the pending result, fails to re-arm
    bus.fake.clear();
    Poll();
    ExpectBoth(false);
    EXPECT_EQ(bus.fake.read_count(), 0);

    bus.fail_writes = false;
    Poll();
    Poll();
    ExpectBoth(true);
}

TEST_F(SHT3xTest, FailedInitIsRetried) {
    bus.fail_writes = true;
    EXPECT_FALSE(temp.Init().ok());
    Poll();
    ExpectBoth(false);

    bus.fail_writes = false;
    Poll();
    Poll();
    ExpectBoth(true);
}

}  // namespace
}  // namespace firmware
