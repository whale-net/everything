#pragma once

// Turns what the network is doing into recorded attempt results.

#include <cstdint>

#include "firmware/credentials/attempt_result.h"

namespace firmware {

// An unreachable server with Wi-Fi down is really "no network".
class NetworkAwareAttemptLog final : public IAttemptLog {
 public:
  NetworkAwareAttemptLog(IAttemptLog& inner, bool (*wifi_up)())
      : inner_(inner), wifi_up_(wifi_up) {}

  void Record(Attempt attempt, AttemptResult result) override;
  AttemptResult Last(Attempt attempt) override { return inner_.Last(attempt); }

 private:
  IAttemptLog& inner_;
  bool (*wifi_up_)();
};

// Records the connection result from the broker link. Writes only on a change
// of situation, so it is safe to call on every loop pass.
class ConnectionMonitor {
 public:
  // Long enough for a normal association after boot or a brief drop.
  static constexpr uint32_t kNoNetworkAfterMs = 30 * 1000;

  explicit ConnectionMonitor(IAttemptLog& log) : log_(log) {}

  // connect_count is the number of broker sessions established so far.
  void Update(uint32_t now_ms, bool wifi_up, uint32_t connect_count,
              bool backing_off);

 private:
  IAttemptLog& log_;
  uint32_t seen_connects_ = 0;
  uint32_t down_since_ms_ = 0;
  bool wifi_down_ = false;
  bool reported_down_ = false;
  bool was_backing_off_ = false;
};

}  // namespace firmware
