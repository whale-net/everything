#include "firmware/ota/updater.h"

namespace firmware::ota {

const char* VerdictReason(Verdict v) {
  switch (v) {
    case Verdict::kAccept: return "";
    case Verdict::kWrongHardwareTarget: return "wrong hardware target";
    case Verdict::kBadSignature: return "bad signature";
    case Verdict::kWrongChannel: return "wrong channel";
    case Verdict::kNotNewer: return "not newer than mark";
    case Verdict::kSizeOrDigestMismatch: return "size or digest mismatch";
  }
  return "";
}

Outcome Updater::Handle(const BoardState& board, const OfferInfo& offer,
                        bool unprompted) {
  // The server keeps offering a build after it has been installed.
  if (offer.build == board.running_build) return Outcome::kSkippedRunning;

  RollbackTracker tracker = store_->LoadTracker();
  if (unprompted &&
      (offer.build == *tried_build_ || offer.build == tracker.build())) {
    return Outcome::kSkippedAlreadyTried;
  }
  if (!tracker.MayAttempt(offer.build)) {
    store_->SaveTracker(tracker);
    return Outcome::kSkippedRollbackLimit;
  }
  store_->SaveTracker(tracker);
  *tried_build_ = offer.build;

  for (int attempt = 1; attempt <= kDownloadAttempts; ++attempt) {
    uint32_t wait = DownloadBackoffMs(attempt);
    if (wait > 0) sleeper_->SleepMs(wait);
    Receiver rx(board, slot_, verifier_, offer.build, offer.size);
    bool ok = dl_->Download(offer.url, &rx);
    if (rx.state() == Receiver::State::kRejected) {
      // A policy/digest verdict is final; do not re-download the same bytes.
      store_->SaveResult(Result::kRejected, VerdictReason(rx.verdict()));
      return Outcome::kRejected;
    }
    if (!ok || rx.state() != Receiver::State::kDone) {
      rx.Cancel();  // truncated or failed transfer: retry
      continue;
    }
    if (rx.Finish()) {
      store_->SavePending({true, rx.envelope().build, rx.envelope().channel});
      store_->SaveResult(Result::kNone, "");
      return Outcome::kInstalled;
    }
    if (rx.state() == Receiver::State::kRejected) {
      store_->SaveResult(Result::kRejected, VerdictReason(rx.verdict()));
      return Outcome::kRejected;
    }
  }
  store_->SaveResult(Result::kDownloadFailed, "download failed");
  return Outcome::kDownloadFailed;
}

PendingVerify::Action PendingVerify::Poll(uint32_t now_ms) {
  if (!pending_ || done_) return Action::kNone;
  if (clock_ && token_ && broker_) {
    done_ = true;
    return Action::kMarkValid;
  }
  if (now_ms - boot_ms_ >= kDeadlineMs) {
    done_ = true;
    return Action::kRollback;
  }
  return Action::kNone;
}

void ApplyPendingDecision(IOtaStore* store, const PendingInfo& p,
                          PendingVerify::Action a) {
  if (!p.valid) return;
  if (a == PendingVerify::Action::kMarkValid) {
    if (RaisesMark(p.channel)) store->RaiseMark(p.build);
    store->SavePending({});
    store->SaveResult(Result::kApplied, "");
  } else if (a == PendingVerify::Action::kRollback) {
    RollbackTracker t = store->LoadTracker();
    t.RecordRollback(p.build);
    store->SaveTracker(t);
    store->SavePending({});
    store->SaveResult(Result::kRolledBack, "no reconnect within 5 minutes");
  }
}

}  // namespace firmware::ota
