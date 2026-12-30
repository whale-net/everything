#include "firmware/i2c/bus_recovery.h"

#include "pw_log/log.h"

namespace firmware {

namespace {

// Eight data bits plus the ACK: the most a device can still be waiting to send.
constexpr int kMaxClockPulses = 9;

void SetSclAndWait(II2CLines& lines, bool release) {
  lines.SetScl(release);
  lines.DelayHalfBit();
}

void SetSdaAndWait(II2CLines& lines, bool release) {
  lines.SetSda(release);
  lines.DelayHalfBit();
}

}  // namespace

bool ReleaseI2CBus(II2CLines& lines) {
  lines.StopDriver();
  lines.DelayHalfBit();
  bool free = false;
  // With SCL held low there is nothing to clock or signal.
  if (lines.SclHigh()) {
    for (int i = 0; i < kMaxClockPulses && !lines.SdaHigh(); ++i) {
      SetSclAndWait(lines, false);
      SetSclAndWait(lines, true);
    }
    // STOP: SDA rises while SCL is high.
    SetSclAndWait(lines, false);
    SetSdaAndWait(lines, false);
    SetSclAndWait(lines, true);
    SetSdaAndWait(lines, true);
    free = lines.SdaHigh() && lines.SclHigh();
  }
  lines.StartDriver();
  return free;
}

void BusRecovery::OnFailure() {
  if (failures_ < kFailuresBeforeRecovery) ++failures_;
  const bool held = !lines_.SdaHigh() || !lines_.SclHigh();
  if (!held && failures_ < kFailuresBeforeRecovery) return;

  const uint32_t now = clock_fn_();
  if (attempted_ && now - last_attempt_ms_ < kMinIntervalMs) return;
  attempted_ = true;
  last_attempt_ms_ = now;

  const bool free = ReleaseI2CBus(lines_);
  if (!free) {
    if (!stuck_) {
      PW_LOG_ERROR("I2C bus held low, recovery failed; retrying quietly");
    }
    stuck_ = true;
  } else if (held && !stuck_) {
    PW_LOG_WARN("I2C bus was held low and has been released");
  }
}

void BusRecovery::OnSuccess() {
  if (stuck_) PW_LOG_INFO("I2C bus working again");
  failures_ = 0;
  attempted_ = false;
  stuck_ = false;
}

}  // namespace firmware
