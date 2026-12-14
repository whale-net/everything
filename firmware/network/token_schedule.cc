#include "firmware/network/token_schedule.h"

namespace firmware::network {
namespace {
bool Reached(uint32_t now, uint32_t deadline) {
  return static_cast<int32_t>(now - deadline) >= 0;
}
}  // namespace

bool TokenSchedule::Due(uint32_t now_ms) const {
  if (!has_token_ && failures_ == 0) return true;
  return Reached(now_ms, next_attempt_ms_);
}

void TokenSchedule::OnSuccess(uint32_t now_ms, int64_t lifetime_s) {
  // Clamp to 24 days so ms arithmetic stays in int32 range.
  if (lifetime_s < 1) lifetime_s = 1;
  if (lifetime_s > 24 * 86400) lifetime_s = 24 * 86400;
  uint32_t life_ms = static_cast<uint32_t>(lifetime_s) * 1000u;
  has_token_ = true;
  failures_ = 0;
  next_attempt_ms_ =
      now_ms + static_cast<uint32_t>(static_cast<uint64_t>(life_ms) *
                                     kRenewNumerator / 100u);
  expiry_ms_ = now_ms + life_ms;
}

void TokenSchedule::OnFailure(uint32_t now_ms) {
  uint32_t shift = failures_ < 16 ? failures_ : 16;
  uint64_t wait = static_cast<uint64_t>(kRetryInitialMs) << shift;
  if (wait > kRetryMaxMs) wait = kRetryMaxMs;
  ++failures_;
  next_attempt_ms_ = now_ms + static_cast<uint32_t>(wait);
}

bool TokenSchedule::Expired(uint32_t now_ms) const {
  return has_token_ && Reached(now_ms, expiry_ms_);
}

}  // namespace firmware::network
