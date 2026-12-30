#pragma once

// Recovery for a wedged I2C bus. Host-compilable: the hardware sits behind
// II2CLines.

#include <cstdint>

namespace firmware {

// Direct control of the bus pins, for when the I2C driver cannot make progress.
class II2CLines {
 public:
  virtual ~II2CLines() = default;

  // Stop the I2C driver and take both pins as released open-drain GPIOs.
  virtual void StopDriver() = 0;
  // Hand the pins back and reinitialise the driver.
  virtual void StartDriver() = 0;

  // Actual level on the wire. Must work with the driver running or stopped.
  virtual bool SdaHigh() = 0;
  virtual bool SclHigh() = 0;

  // true releases the line to its pull-up, false drives it low.
  virtual void SetSda(bool release) = 0;
  virtual void SetScl(bool release) = 0;

  virtual void DelayHalfBit() = 0;
};

// Clocks SCL until a device holding SDA lets go, issues a STOP and restarts the
// driver. Returns false if a line is still held low afterwards.
bool ReleaseI2CBus(II2CLines& lines);

// Decides when a failed transaction warrants ReleaseI2CBus(). A NACK from an
// absent device leaves both lines high and fails only that device, so it takes
// several failures with no success in between; a line held low recovers at once.
class BusRecovery {
 public:
  static constexpr uint32_t kFailuresBeforeRecovery = 3;
  // Spacing between attempts while nothing on the bus succeeds.
  static constexpr uint32_t kMinIntervalMs = 5000;

  BusRecovery(II2CLines& lines, uint32_t (*clock_fn)())
      : lines_(lines), clock_fn_(clock_fn) {}

  // Call once per failed transaction, before retrying it.
  void OnFailure();
  // Call after every successful transaction.
  void OnSuccess();

 private:
  II2CLines& lines_;
  uint32_t (*clock_fn_)();
  uint32_t failures_ = 0;
  uint32_t last_attempt_ms_ = 0;
  bool attempted_ = false;
  bool stuck_ = false;  // logged once until the bus works again
};

}  // namespace firmware
