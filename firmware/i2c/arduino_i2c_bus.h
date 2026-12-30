#pragma once

// ArduinoI2CBus — II2CBus implementation backed by the Arduino Wire library.
//
// Only compiles for device targets; target_compatible_with is enforced in
// BUILD.bazel. Do not include this header in host-compiled code or tests —
// use FakeI2CBus instead.

#include <cstdint>

#include "firmware/i2c/bus_recovery.h"
#include "firmware/i2c/i2c_bus.h"
#include "pw_status/status.h"

namespace firmware {

class ArduinoI2CBus final : public II2CBus, private II2CLines {
 public:
  ArduinoI2CBus();

  pw::Status Init(uint8_t sda_pin, uint8_t scl_pin) override;

  pw::Status Write(uint8_t address,
                   const uint8_t* data,
                   size_t len) override;

  pw::Status Read(uint8_t address, uint8_t* buf, size_t len) override;

  pw::Status ReadRegister(uint8_t address,
                          uint8_t reg,
                          uint8_t* buf,
                          size_t len) override;

  pw::Status WriteRegister(uint8_t address,
                           uint8_t reg,
                           const uint8_t* data,
                           size_t len) override;

 private:
  uint8_t sda_pin_ = 0;
  uint8_t scl_pin_ = 0;
  BusRecovery recovery_;

  // Runs `attempt`, and once more after giving recovery a chance on failure.
  template <typename Attempt>
  pw::Status Transact(Attempt attempt);

  // II2CLines
  void StopDriver() override;
  void StartDriver() override;
  bool SdaHigh() override;
  bool SclHigh() override;
  void SetSda(bool release) override;
  void SetScl(bool release) override;
  void DelayHalfBit() override;
};

}  // namespace firmware
