#pragma once

// FakeI2CBus wrapper whose reads and writes can be failed independently and
// for as long as a test needs, which one-shot InjectError() cannot express.

#include <cstddef>
#include <cstdint>

#include "firmware/i2c/fake_i2c_bus.h"
#include "firmware/i2c/i2c_bus.h"
#include "pw_status/status.h"

namespace firmware {
namespace testing {

class SwitchableI2CBus final : public II2CBus {
 public:
  FakeI2CBus fake;
  bool fail_reads = false;   // Read and ReadRegister
  bool fail_writes = false;  // Write and WriteRegister
  int fail_register = -1;    // ReadRegister of this register only
  int fail_address = -1;     // every transaction to this device only

  pw::Status Init(uint8_t sda, uint8_t scl) override {
      return fake.Init(sda, scl);
  }
  pw::Status Write(uint8_t a, const uint8_t* d, size_t n) override {
      return fail_writes || a == fail_address ? pw::Status::Unavailable()
                                              : fake.Write(a, d, n);
  }
  pw::Status Read(uint8_t a, uint8_t* buf, size_t n) override {
      return fail_reads || a == fail_address ? pw::Status::Unavailable()
                                             : fake.Read(a, buf, n);
  }
  pw::Status ReadRegister(uint8_t a, uint8_t reg, uint8_t* buf,
                          size_t n) override {
      if (fail_reads || reg == fail_register || a == fail_address) {
          return pw::Status::Unavailable();
      }
      return fake.ReadRegister(a, reg, buf, n);
  }
  pw::Status WriteRegister(uint8_t a, uint8_t reg, const uint8_t* d,
                           size_t n) override {
      return fail_writes || a == fail_address
                 ? pw::Status::Unavailable()
                 : fake.WriteRegister(a, reg, d, n);
  }
};

}  // namespace testing
}  // namespace firmware
