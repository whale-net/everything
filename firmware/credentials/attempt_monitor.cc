#include "firmware/credentials/attempt_monitor.h"

namespace firmware {

void NetworkAwareAttemptLog::Record(Attempt attempt, AttemptResult result) {
  if (result == AttemptResult::kServerUnreachable && !wifi_up_()) {
    result = AttemptResult::kNoNetwork;
  }
  inner_.Record(attempt, result);
}

void ConnectionMonitor::Update(uint32_t now_ms, bool wifi_up,
                               uint32_t connect_count, bool backing_off) {
  if (connect_count != seen_connects_) {
    seen_connects_ = connect_count;
    log_.Record(Attempt::kConnection, AttemptResult::kOk);
  }

  if (wifi_up) {
    wifi_down_ = false;
    // A refused credential is why the broker then turns the board away.
    if (backing_off && !was_backing_off_ &&
        log_.Last(Attempt::kConnection) != AttemptResult::kCredentialRefused) {
      log_.Record(Attempt::kConnection, AttemptResult::kBrokerFailed);
    }
  } else if (!wifi_down_) {
    wifi_down_ = true;
    reported_down_ = false;
    down_since_ms_ = now_ms;
  } else if (!reported_down_ && now_ms - down_since_ms_ >= kNoNetworkAfterMs) {
    reported_down_ = true;
    log_.Record(Attempt::kConnection, AttemptResult::kNoNetwork);
  }
  was_backing_off_ = backing_off;
}

}  // namespace firmware
