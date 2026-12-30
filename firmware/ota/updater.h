#pragma once

// Orchestrates one offered update: rollback-retry gate, download with
// backoff, signature/anti-rollback checks (via Receiver), result recording.
// Also holds the pending-verify deadline logic. Platform I/O is injected.

#include <cstddef>
#include <cstdint>

#include "firmware/ota/ota_policy.h"
#include "firmware/ota/receiver.h"

namespace firmware::ota {

// Values match firmware_UpdateResult.
enum class Result : uint8_t {
  kNone = 0, kApplied = 1, kRejected = 2, kDownloadFailed = 3, kRolledBack = 4,
};

const char* VerdictReason(Verdict v);

struct PendingInfo {
  bool valid = false;
  uint32_t build = 0;
  Channel channel = Channel::kProd;
};

// Persisted OTA state (NVS on device).
class IOtaStore {
 public:
  virtual ~IOtaStore() = default;
  virtual RollbackTracker LoadTracker() = 0;
  virtual void SaveTracker(const RollbackTracker& t) = 0;
  virtual void SaveResult(Result r, const char* reason) = 0;
  virtual void SavePending(const PendingInfo& p) = 0;
  virtual PendingInfo LoadPending() = 0;
  virtual void RaiseMark(uint32_t build) = 0;
};

// Streams the offered URL into sink; false on any transport failure.
class IDownloader {
 public:
  virtual ~IDownloader() = default;
  virtual bool Download(const char* url, Receiver* sink) = 0;
};

class ISleeper {
 public:
  virtual ~ISleeper() = default;
  virtual void SleepMs(uint32_t ms) = 0;
};

struct OfferInfo {
  uint32_t build = 0;
  uint32_t size = 0;
  const char* url = "";
};

enum class Outcome : uint8_t {
  kSkippedRollbackLimit,  // build rolled back too often
  kSkippedRunning,        // offer is for the build already running
  kSkippedAlreadyTried,   // unprompted check re-offered a failed build
  kInstalled,             // slot committed; caller restarts into it
  kRejected,
  kDownloadFailed,
};

class Updater {
 public:
  // `tried_build` outlives the Updater: the last build attempted this boot.
  Updater(IOtaStore* store, IDownloader* dl, ISleeper* sleeper,
          ISlotWriter* slot, ISignatureVerifier* verifier,
          uint32_t* tried_build)
      : store_(store), dl_(dl), sleeper_(sleeper), slot_(slot),
        verifier_(verifier), tried_build_(tried_build) {}

  // Handles one offer from a credential exchange. Never reads dev_ota from
  // the offer: `board` comes from local persisted state only. An unprompted
  // (periodic) check starts only a build not yet attempted or rolled back, so
  // it cannot loop on a failing one or use up its retries.
  Outcome Handle(const BoardState& board, const OfferInfo& offer,
                 bool unprompted = false);

 private:
  IOtaStore* store_;
  IDownloader* dl_;
  ISleeper* sleeper_;
  ISlotWriter* slot_;
  ISignatureVerifier* verifier_;
  uint32_t* tried_build_;
};

// Deferred mark-valid for a freshly installed image.
class PendingVerify {
 public:
  static constexpr uint32_t kDeadlineMs = 5 * 60 * 1000;
  enum class Action : uint8_t { kNone, kMarkValid, kRollback };

  PendingVerify(bool pending, uint32_t boot_ms) : pending_(pending), boot_ms_(boot_ms) {}

  void NoteClockSet() { clock_ = true; }
  void NoteTokenObtained() { token_ = true; }
  void NoteBrokerConnected() { broker_ = true; }
  // Call periodically; kMarkValid/kRollback are returned once.
  Action Poll(uint32_t now_ms);

 private:
  bool pending_;
  uint32_t boot_ms_;
  bool clock_ = false, token_ = false, broker_ = false, done_ = false;
};

// Records the decision for a pending image: mark-valid raises the mark for
// prod images; rollback records the rolled-back build and result.
void ApplyPendingDecision(IOtaStore* store, const PendingInfo& p,
                          PendingVerify::Action a);

}  // namespace firmware::ota
