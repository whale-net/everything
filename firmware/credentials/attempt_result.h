#pragma once

// Outcome of the board's last enrolment and last connection, kept across
// reboots so the provisioning page can say why a board is not reporting.

#include <cstdint>

namespace firmware {

// The device-api refuses a wrong and an expired code identically, so both are
// kCodeRefused. Values are persisted: append only.
enum class AttemptResult : uint8_t {
  kNone = 0,  // never attempted
  kOk = 1,
  kNoNetwork = 2,
  kServerUnreachable = 3,
  kCodeRefused = 4,
  kCredentialRefused = 5,
  kServerError = 6,
  kBrokerFailed = 7,
};

enum class Attempt : uint8_t { kEnrolment, kConnection };

class IAttemptLog {
 public:
  virtual ~IAttemptLog() = default;
  // Implementations skip the write when the stored result is unchanged.
  virtual void Record(Attempt attempt, AttemptResult result) = 0;
  virtual AttemptResult Last(Attempt attempt) = 0;
};

}  // namespace firmware
