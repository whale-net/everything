#pragma once

// Decides whether an offered signed image may be installed, and tracks
// rolled-back build retries. Host-testable; no ESP32 dependencies.

#include <cstdint>

namespace firmware::ota {

enum class Channel : uint8_t { kProd, kDev };

enum class Verdict : uint8_t {
  kAccept,
  kWrongHardwareTarget,
  kBadSignature,
  kWrongChannel,
  kNotNewer,
  kSizeOrDigestMismatch,
};

// Parsed image envelope; signature is checked by the caller into `sig_ok`.
struct Offer {
  const char* hardware_target = "";
  Channel channel = Channel::kProd;
  uint32_t build_number = 0;
  bool signature_ok = false;    // verified against the key slot for `channel`
  bool size_digest_ok = false;
};

struct BoardState {
  const char* hardware_target = "";
  uint32_t anti_rollback_mark = 0;
  uint32_t running_build = 0;
  bool dev_ota = false;
};

// Evaluates an offer against board state.
Verdict Evaluate(const BoardState& board, const Offer& offer);

// A prod install raises the anti-rollback mark; a dev install never does.
inline bool RaisesMark(Channel c) { return c == Channel::kProd; }

// Waits before download attempt `attempt` (1-based): 0, then 2s, 4s, ...
// Returns 0 once `attempt` exceeds kDownloadAttempts.
constexpr int kDownloadAttempts = 3;
uint32_t DownloadBackoffMs(int attempt);

// Tracks retries of a build that was rolled back.
class RollbackTracker {
 public:
  static constexpr int kMaxRetries = 3;
  RollbackTracker() = default;
  RollbackTracker(uint32_t build, int retries) : build_(build), retries_(retries) {}
  void RecordRollback(uint32_t build);
  uint32_t build() const { return build_; }
  int retries() const { return retries_; }
  // True if `build` may be attempted at this credential exchange.
  bool MayAttempt(uint32_t build);

 private:
  uint32_t build_ = 0;
  int retries_ = 0;
  bool blocked_ = false;
};

}  // namespace firmware::ota
