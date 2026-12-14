#include "firmware/ota/ota_policy.h"

namespace firmware::ota {

Verdict Evaluate(const BoardState&, const Offer&) {
  return Verdict::kBadSignature;  // TODO(implementation)
}

void RollbackTracker::RecordRollback(uint32_t) {}

bool RollbackTracker::MayAttempt(uint32_t) { return true; }

}  // namespace firmware::ota
