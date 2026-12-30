#include "firmware/i2c/bus_recovery.h"

#include <cstdint>
#include <string>
#include <string_view>
#include <vector>

#include "pw_log_basic/log_basic.h"
#include "pw_sys_io/sys_io.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

constexpr int kNeverFreed = 1 << 30;

// Open-drain bus model: a line is high only if neither side pulls it low.
class FakeI2CLines final : public II2CLines {
 public:
  // A device holds SDA low until it has seen `clocks` rising SCL edges.
  void HoldSda(int clocks) { sda_hold_clocks_ = clocks; }
  void HoldScl(bool held) { scl_held_ = held; }

  void StopDriver() override {
    ++stops_of_driver;
    driver_running = false;
    scl_master_ = true;
    sda_master_ = true;
  }
  void StartDriver() override {
    ++starts_of_driver;
    driver_running = true;
  }
  bool SdaHigh() override { return sda_master_ && sda_hold_clocks_ == 0; }
  bool SclHigh() override { return scl_master_ && !scl_held_; }

  void SetSda(bool release) override {
    NoteLineWrite();
    const bool was_high = SdaHigh();
    sda_master_ = release;
    // STOP condition: SDA rises while SCL is high.
    if (!was_high && SdaHigh() && SclHigh()) ++stop_conditions;
  }
  void SetScl(bool release) override {
    NoteLineWrite();
    const bool was_high = SclHigh();
    scl_master_ = release;
    if (!was_high && SclHigh()) {
      ++clock_pulses;
      if (sda_hold_clocks_ > 0) --sda_hold_clocks_;
    }
  }
  void DelayHalfBit() override {}

  bool driver_running = true;
  int stops_of_driver = 0;  // one per recovery attempt
  int starts_of_driver = 0;
  int clock_pulses = 0;
  int stop_conditions = 0;
  int line_writes = 0;
  int writes_with_driver_running = 0;

 private:
  void NoteLineWrite() {
    ++line_writes;
    if (driver_running) ++writes_with_driver_running;
  }

  int sda_hold_clocks_ = 0;
  bool scl_held_ = false;
  bool sda_master_ = true;
  bool scl_master_ = true;
};

// ── ReleaseI2CBus ────────────────────────────────────────────────────────────

TEST(ReleaseI2CBus, ClocksUntilSdaIsFreeThenIssuesStop) {
  for (int held_for = 1; held_for <= 9; ++held_for) {
    FakeI2CLines lines;
    lines.HoldSda(held_for);
    EXPECT_TRUE(ReleaseI2CBus(lines));
    // The data clocks, plus the one that frames the STOP.
    EXPECT_EQ(lines.clock_pulses, held_for + 1);
    EXPECT_EQ(lines.stop_conditions, 1);
    EXPECT_TRUE(lines.SdaHigh());
    EXPECT_TRUE(lines.SclHigh());
  }
}

TEST(ReleaseI2CBus, DrivesTheLinesOnlyWhileTheDriverIsStopped) {
  FakeI2CLines lines;
  lines.HoldSda(4);
  EXPECT_TRUE(ReleaseI2CBus(lines));
  EXPECT_EQ(lines.stops_of_driver, 1);
  EXPECT_EQ(lines.starts_of_driver, 1);
  EXPECT_EQ(lines.writes_with_driver_running, 0);
  EXPECT_TRUE(lines.driver_running);
}

TEST(ReleaseI2CBus, GivesUpAfterNineClocksWhenSdaIsNeverFreed) {
  FakeI2CLines lines;
  lines.HoldSda(kNeverFreed);
  EXPECT_FALSE(ReleaseI2CBus(lines));
  EXPECT_EQ(lines.clock_pulses, 10);  // 9 data clocks and the STOP attempt
  EXPECT_EQ(lines.stop_conditions, 0);
  EXPECT_TRUE(lines.driver_running);
}

TEST(ReleaseI2CBus, LeavesTheLinesAloneWhenSclIsHeldLow) {
  FakeI2CLines lines;
  lines.HoldScl(true);
  EXPECT_FALSE(ReleaseI2CBus(lines));
  EXPECT_EQ(lines.line_writes, 0);
  EXPECT_EQ(lines.stops_of_driver, 1);
  EXPECT_TRUE(lines.driver_running);
}

// ── BusRecovery ──────────────────────────────────────────────────────────────

uint32_t recovery_now_ms = 0;
uint32_t RecoveryNowMs() { return recovery_now_ms; }

std::vector<std::string>& RecoveryLogs() {
  static std::vector<std::string> logs;
  return logs;
}

class BusRecoveryTest : public ::testing::Test {
 protected:
  void SetUp() override {
    recovery_now_ms = 1000;
    RecoveryLogs().clear();
  }

  // Logs are captured only around the code under test, so that assertion
  // failures still reach the test output.
  void Fail() {
    Capture();
    recovery_.OnFailure();
    Restore();
  }
  void Succeed() {
    Capture();
    recovery_.OnSuccess();
    Restore();
  }
  int Attempts() const { return lines_.stops_of_driver; }
  static size_t LogCount() { return RecoveryLogs().size(); }

  FakeI2CLines lines_;
  BusRecovery recovery_{lines_, RecoveryNowMs};

 private:
  static void Capture() {
    pw::log_basic::SetOutput([](std::string_view line) {
      RecoveryLogs().emplace_back(line);
    });
  }
  static void Restore() {
    pw::log_basic::SetOutput([](std::string_view line) {
      pw::sys_io::WriteLine(line).IgnoreError();
    });
  }
};

TEST_F(BusRecoveryTest, RecoversAtOnceWhenSdaIsHeld) {
  lines_.HoldSda(3);
  Fail();
  EXPECT_EQ(Attempts(), 1);
  EXPECT_TRUE(lines_.SdaHigh());
}

TEST_F(BusRecoveryTest, RecoversAtOnceWhenSclIsHeld) {
  lines_.HoldScl(true);
  Fail();
  EXPECT_EQ(Attempts(), 1);
}

TEST_F(BusRecoveryTest, WithBothLinesHighWaitsForTheThirdFailure) {
  Fail();
  Fail();
  EXPECT_EQ(Attempts(), 0);
  Fail();
  EXPECT_EQ(Attempts(), 1);
}

TEST_F(BusRecoveryTest, SuccessResetsTheFailureCount) {
  Fail();
  Fail();
  Succeed();
  Fail();
  Fail();
  EXPECT_EQ(Attempts(), 0);
}

TEST_F(BusRecoveryTest, AnAbsentSensorBesideHealthyOnesNeverDisturbsTheBus) {
  for (int cycle = 0; cycle < 100; ++cycle) {
    Fail();  // the absent sensor
    Succeed();  // any other sensor
    recovery_now_ms += 1000;
  }
  EXPECT_EQ(Attempts(), 0);
  EXPECT_EQ(LogCount(), 0u);
}

TEST_F(BusRecoveryTest, SpacesAttemptsFiveSecondsApartWhileNothingSucceeds) {
  lines_.HoldSda(kNeverFreed);
  Fail();
  EXPECT_EQ(Attempts(), 1);
  recovery_now_ms += 4999;
  Fail();
  Fail();
  Fail();
  EXPECT_EQ(Attempts(), 1);
  recovery_now_ms += 1;
  Fail();
  EXPECT_EQ(Attempts(), 2);
}

TEST_F(BusRecoveryTest, SpacingHoldsAcrossClockWraparound) {
  lines_.HoldSda(kNeverFreed);
  recovery_now_ms = UINT32_MAX - 100;
  Fail();
  recovery_now_ms += 4999;
  Fail();
  EXPECT_EQ(Attempts(), 1);
  recovery_now_ms += 1;
  Fail();
  EXPECT_EQ(Attempts(), 2);
}

TEST_F(BusRecoveryTest, SuccessAllowsTheNextRecoveryImmediately) {
  lines_.HoldSda(2);
  Fail();
  Succeed();
  lines_.HoldSda(2);
  Fail();
  EXPECT_EQ(Attempts(), 2);
}

TEST_F(BusRecoveryTest, AStuckBusIsLoggedOnceUntilItWorksAgain) {
  lines_.HoldSda(kNeverFreed);
  for (int i = 0; i < 100; ++i) {
    Fail();
    recovery_now_ms += 5000;
  }
  EXPECT_EQ(Attempts(), 100);
  EXPECT_EQ(LogCount(), 1u);

  lines_.HoldSda(0);
  Succeed();
  Succeed();
  EXPECT_EQ(LogCount(), 2u);

  // A new wedge is reported again.
  lines_.HoldSda(kNeverFreed);
  Fail();
  EXPECT_EQ(LogCount(), 3u);
}

TEST_F(BusRecoveryTest, ReleasingAHeldBusIsLogged) {
  lines_.HoldSda(3);
  Fail();
  EXPECT_EQ(LogCount(), 1u);
}

TEST_F(BusRecoveryTest, RepeatedNacksOnAnIdleBusAreNotLogged) {
  for (int i = 0; i < 100; ++i) {
    Fail();
    recovery_now_ms += 5000;
  }
  EXPECT_EQ(Attempts(), 98);
  EXPECT_EQ(LogCount(), 0u);
}

}  // namespace
}  // namespace firmware
