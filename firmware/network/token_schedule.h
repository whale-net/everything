#pragma once

#include <cstdint>

namespace firmware::network {

// Decides when to fetch a broker login. Renews at 80% of the lifetime; on
// failure retries with capped backoff so a new login lands well inside 15 min
// of the device service returning. All times are uint32 ms, wrap-safe.
class TokenSchedule {
 public:
  static constexpr uint32_t kRenewNumerator = 80;   // percent of lifetime
  static constexpr uint32_t kRetryInitialMs = 5'000;
  static constexpr uint32_t kRetryMaxMs = 5 * 60'000;

  // Fetch needed now: never had a token, 80% point passed, or retry due.
  bool Due(uint32_t now_ms) const;

  // A token arrived valid for `lifetime_s` seconds.
  void OnSuccess(uint32_t now_ms, int64_t lifetime_s);

  // A fetch attempt failed; schedules the next retry.
  void OnFailure(uint32_t now_ms);

  // True once the current token's lifetime has fully elapsed.
  bool Expired(uint32_t now_ms) const;

  bool has_token() const { return has_token_; }
  uint32_t consecutive_failures() const { return failures_; }

 private:
  bool has_token_ = false;
  uint32_t next_attempt_ms_ = 0;
  uint32_t expiry_ms_ = 0;
  uint32_t failures_ = 0;
};

}  // namespace firmware::network
