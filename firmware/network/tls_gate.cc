#include "firmware/network/tls_gate.h"

namespace firmware::network {

bool TlsGate::ClockReady() {
  if (!started_) {
    hooks_.start_sntp();
    started_ = true;
  }
  return hooks_.now_epoch_sec() >= kMinValidEpochSec;
}

}  // namespace firmware::network
