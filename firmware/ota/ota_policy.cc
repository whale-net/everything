#include "firmware/ota/ota_policy.h"

#include <cstring>

namespace firmware::ota {

Verdict Evaluate(const BoardState& board, const Offer& offer) {
  if (std::strcmp(board.hardware_target, offer.hardware_target) != 0) {
    return Verdict::kWrongHardwareTarget;
  }
  // Dev images are honoured only when dev-update mode is on.
  if (offer.channel == Channel::kDev && !board.dev_ota) {
    return Verdict::kWrongChannel;
  }
  if (!offer.signature_ok) return Verdict::kBadSignature;
  if (!offer.size_digest_ok) return Verdict::kSizeOrDigestMismatch;
  if (offer.channel == Channel::kProd &&
      offer.build_number <= board.anti_rollback_mark) {
    return Verdict::kNotNewer;
  }
  return Verdict::kAccept;
}

uint32_t DownloadBackoffMs(int attempt) {
  if (attempt <= 1 || attempt > kDownloadAttempts) return 0;
  return 1000u << (attempt - 1);
}

void RollbackTracker::RecordRollback(uint32_t build) {
  if (build != build_) {
    build_ = build;
    retries_ = 0;
    blocked_ = false;
  }
  if (retries_ >= kMaxRetries) {
    blocked_ = true;
  }
}

bool RollbackTracker::MayAttempt(uint32_t build) {
  if (build != build_) return true;  // a different build resets the limit
  if (blocked_) return false;
  if (retries_ >= kMaxRetries) return false;
  ++retries_;
  return true;
}

}  // namespace firmware::ota
