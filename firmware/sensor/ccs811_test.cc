// Host-side unit tests for CCS811 failure and recovery.

#include "firmware/sensor/ccs811.h"

#include "firmware/sensor/switchable_i2c_bus.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

static uint32_t g_ccs811_millis = 0;
static uint32_t Ccs811Millis() { return g_ccs811_millis; }

constexpr uint8_t kCcs811Addr = 0x5A;
constexpr uint8_t kCcs811StatusReg = 0x00;
constexpr uint8_t kCcs811ResultReg = 0x02;
constexpr uint8_t kCcs811HwIdReg = 0x20;
constexpr uint8_t kCcs811AppStartReg = 0xF4;
constexpr uint8_t kCcs811Ready = 0x98;     // app mode, app valid, data ready
constexpr uint8_t kCcs811NoData = 0x90;    // app mode, app valid
constexpr uint8_t kCcs811BootMode = 0x10;  // app valid only

class CCS811Test : public ::testing::Test {
 protected:
  void SetUp() override {
      g_ccs811_millis = 0;
      bus.fake.SetRegisterData(kCcs811Addr, kCcs811HwIdReg, {0x81});
      SetStatus(kCcs811Ready);
      SetResult(400, 10);
  }

  void SetStatus(uint8_t status) {
      bus.fake.SetRegisterData(kCcs811Addr, kCcs811StatusReg, {status});
  }

  void SetResult(uint16_t eco2_ppm, uint16_t tvoc_ppb) {
      bus.fake.SetRegisterData(
          kCcs811Addr, kCcs811ResultReg,
          {uint8_t(eco2_ppm >> 8), uint8_t(eco2_ppm), uint8_t(tvoc_ppb >> 8),
           uint8_t(tvoc_ppb)});
  }

  // Advances past the poll interval, then polls both wrappers.
  void Poll() {
      g_ccs811_millis += 1000;
      e = eco2.Read();
      v = tvoc.Read();
  }

  void ExpectBoth(bool valid) {
      EXPECT_EQ(e.valid, valid);
      EXPECT_EQ(v.valid, valid);
  }

  int AppStartCount() const {
      int n = 0;
      for (const auto& txn : bus.fake.transactions()) {
          if (txn.type == testing::FakeI2CBus::Transaction::Type::kWrite &&
              !txn.data.empty() && txn.data[0] == kCcs811AppStartReg) {
              ++n;
          }
      }
      return n;
  }

  testing::SwitchableI2CBus bus;
  CCS811Device dev{bus, kCcs811Addr, Ccs811Millis};
  CCS811eCO2 eco2{dev, "eco2"};
  CCS811TVOC tvoc{dev, "tvoc"};
  SensorReading e = SensorReading::Invalid();
  SensorReading v = SensorReading::Invalid();
};

TEST_F(CCS811Test, FailedStatusReadIsInvalidUntilNewMeasurement) {
    ASSERT_TRUE(eco2.Init().ok());
    Poll();
    ExpectBoth(true);
    EXPECT_EQ(e.value, 400.0f);
    EXPECT_EQ(v.value, 10.0f);

    bus.fail_reads = true;
    Poll();
    ExpectBoth(false);
    EXPECT_FALSE(eco2.Read().valid);  // between polls

    // Bus is back but the chip has no new measurement yet.
    bus.fail_reads = false;
    SetStatus(kCcs811NoData);
    Poll();
    ExpectBoth(false);

    SetStatus(kCcs811Ready);
    SetResult(500, 20);
    Poll();
    ExpectBoth(true);
    EXPECT_EQ(e.value, 500.0f);
    EXPECT_EQ(v.value, 20.0f);
}

TEST_F(CCS811Test, FailedResultReadIsInvalidAndRecovers) {
    ASSERT_TRUE(eco2.Init().ok());
    Poll();
    ExpectBoth(true);

    // Status succeeds, the result read fails.
    bus.fail_register = kCcs811ResultReg;
    Poll();
    ExpectBoth(false);

    bus.fail_register = -1;
    Poll();
    ExpectBoth(true);
}

TEST_F(CCS811Test, BootModeIsReinitialised) {
    ASSERT_TRUE(eco2.Init().ok());
    Poll();
    ExpectBoth(true);

    // Power loss leaves the chip in boot mode.
    SetStatus(kCcs811BootMode);
    bus.fake.clear();
    Poll();
    ExpectBoth(false);
    EXPECT_GE(AppStartCount(), 1);

    SetStatus(kCcs811Ready);
    SetResult(600, 30);
    Poll();
    ExpectBoth(true);
    EXPECT_EQ(e.value, 600.0f);
}

TEST_F(CCS811Test, FailedInitIsRetried) {
    bus.fail_reads = true;
    EXPECT_FALSE(eco2.Init().ok());
    Poll();
    ExpectBoth(false);

    bus.fail_reads = false;
    Poll();  // initialises
    Poll();
    ExpectBoth(true);
}

}  // namespace
}  // namespace firmware
