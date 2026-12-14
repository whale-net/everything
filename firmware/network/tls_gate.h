#pragma once

#include <cstdint>

namespace firmware::network {

// Earliest plausible wall-clock (2025-09-03, Root YR notBefore). Anything
// earlier means SNTP has not set the clock and cert validity can't be judged.
inline constexpr int64_t kMinValidEpochSec = 1756857600;

// Tracks SNTP sync so no TLS handshake starts before the clock is set.
class TlsGate {
 public:
  struct Hooks {
    void (*start_sntp)();
    int64_t (*now_epoch_sec)();
  };

  explicit TlsGate(Hooks hooks) : hooks_(hooks) {}

  // Starts SNTP once, then returns true only when the clock is valid.
  bool ClockReady();

 private:
  Hooks hooks_;
  bool started_ = false;
};

}  // namespace firmware::network
