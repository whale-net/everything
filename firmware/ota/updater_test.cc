#include "firmware/ota/updater.h"

#include <cstring>
#include <vector>

#include "firmware/network/sha256.h"
#include "pw_unit_test/framework.h"

namespace firmware::ota {
namespace {

// Fake signatures: "G<slot>" verifies under that slot only.
class FakeVerifier : public ISignatureVerifier {
 public:
  bool Verify(size_t slot, const uint8_t*, size_t, const uint8_t* sig,
              size_t sig_len) override {
    return sig_len == 2 && sig[0] == 'G' && sig[1] == '0' + slot;
  }
};

class FakeSlot : public ISlotWriter {
 public:
  size_t cap = 4096;
  bool begun = false, committed = false, aborted = false;
  std::vector<uint8_t> data;
  size_t Capacity() override { return cap; }
  bool Begin(uint32_t) override { begun = true; return true; }
  bool Write(const uint8_t* d, size_t n) override {
    data.insert(data.end(), d, d + n);
    return true;
  }
  bool Commit() override { committed = true; return true; }
  void Abort() override { aborted = true; }
};

class FakeStore : public IOtaStore {
 public:
  RollbackTracker tracker;
  Result result = Result::kNone;
  char reason[64] = {};
  PendingInfo pending;
  uint32_t mark = 0;
  int raise_calls = 0;
  RollbackTracker LoadTracker() override { return tracker; }
  void SaveTracker(const RollbackTracker& t) override { tracker = t; }
  void SaveResult(Result r, const char* why) override {
    result = r;
    std::strncpy(reason, why, sizeof(reason) - 1);
  }
  void SavePending(const PendingInfo& p) override { pending = p; }
  PendingInfo LoadPending() override { return pending; }
  void RaiseMark(uint32_t b) override { mark = b; ++raise_calls; }
};

struct ImageSpec {
  const char* target = "esp32-elegoo";
  Channel channel = Channel::kProd;
  uint32_t build = 10;
  const char* sig = "G0";
  bool corrupt_digest = false;
  uint32_t declared_size = 0;  // 0 = actual payload size
};

std::vector<uint8_t> MakeImage(const ImageSpec& s, std::vector<uint8_t> payload) {
  std::vector<uint8_t> h(kHeaderSize, 0);
  std::memcpy(h.data(), "LOTA", 4);
  h[4] = 1;
  h[5] = s.channel == Channel::kProd ? 0 : 1;
  uint32_t size = s.declared_size ? s.declared_size : payload.size();
  for (int i = 0; i < 4; ++i) {
    h[8 + i] = static_cast<uint8_t>(s.build >> (8 * i));
    h[12 + i] = static_cast<uint8_t>(size >> (8 * i));
  }
  network::Sha256 sha;
  sha.Update(payload.data(), payload.size());
  sha.Final(h.data() + 16);
  if (s.corrupt_digest) h[16] ^= 0xff;
  std::strncpy(reinterpret_cast<char*>(h.data() + 48), s.target, kTargetLen);
  h[80] = 2;
  std::memcpy(h.data() + 81, s.sig, 2);
  h.insert(h.end(), payload.begin(), payload.end());
  return h;
}

class FakeDownloader : public IDownloader {
 public:
  std::vector<uint8_t> image;
  int fail_first = 0;
  int calls = 0;
  bool Download(const char*, Receiver* sink) override {
    ++calls;
    if (calls <= fail_first) return false;
    // Stream in odd-sized chunks to exercise header/payload boundaries.
    for (size_t i = 0; i < image.size(); i += 37) {
      size_t n = image.size() - i < 37 ? image.size() - i : 37;
      if (!sink->Feed(image.data() + i, n)) return true;
    }
    return true;
  }
};

class FakeSleeper : public ISleeper {
 public:
  std::vector<uint32_t> waits;
  void SleepMs(uint32_t ms) override { waits.push_back(ms); }
};

struct Rig {
  FakeStore store;
  FakeDownloader dl;
  FakeSleeper sleeper;
  FakeSlot slot;
  FakeVerifier verifier;
  BoardState board;
  std::vector<uint8_t> payload = std::vector<uint8_t>(500, 0xAB);

  Rig() {
    board.hardware_target = "esp32-elegoo";
    board.anti_rollback_mark = 5;
  }
  uint32_t tried_build = 0;
  Outcome Run(const ImageSpec& s, uint32_t offer_size = 0,
              bool unprompted = false) {
    dl.image = MakeImage(s, payload);
    Updater u(&store, &dl, &sleeper, &slot, &verifier, &tried_build);
    OfferInfo o;
    o.build = s.build;
    o.size = offer_size ? offer_size : payload.size();
    o.url = "https://x/fw";
    return u.Handle(board, o, unprompted);
  }
};

TEST(Updater, InstallsValidProdImage) {
  Rig r;
  EXPECT_EQ(r.Run({}), Outcome::kInstalled);
  EXPECT_TRUE(r.slot.committed);
  EXPECT_EQ(r.slot.data, r.payload);
  EXPECT_TRUE(r.store.pending.valid);
  EXPECT_EQ(r.store.pending.build, 10u);
  EXPECT_EQ(r.store.mark, 0u);  // mark rises only after mark-valid
}

TEST(Updater, ProdImageSignedByEitherProdSlot) {
  Rig r;
  ImageSpec s;
  s.sig = "G1";
  EXPECT_EQ(r.Run(s), Outcome::kInstalled);
}

TEST(Updater, BadSignatureRejectedBeforeAnyFlashWrite) {
  Rig r;
  ImageSpec s;
  s.sig = "XX";
  EXPECT_EQ(r.Run(s), Outcome::kRejected);
  EXPECT_FALSE(r.slot.begun);
  EXPECT_EQ(r.store.result, Result::kRejected);
  EXPECT_STREQ(r.store.reason, "bad signature");
  EXPECT_EQ(r.dl.calls, 1);  // verdict is final; no retry
}

TEST(Updater, DevKeyCannotSignProdChannel) {
  Rig r;
  ImageSpec s;
  s.sig = "G2";
  EXPECT_EQ(r.Run(s), Outcome::kRejected);
  EXPECT_STREQ(r.store.reason, "bad signature");
}

TEST(Updater, ProdKeyCannotSignDevChannel) {
  Rig r;
  r.board.dev_ota = true;
  ImageSpec s;
  s.channel = Channel::kDev;
  s.sig = "G0";
  EXPECT_EQ(r.Run(s), Outcome::kRejected);
  EXPECT_STREQ(r.store.reason, "bad signature");
}

TEST(Updater, WrongHardwareTarget) {
  Rig r;
  ImageSpec s;
  s.target = "esp32-other";
  EXPECT_EQ(r.Run(s), Outcome::kRejected);
  EXPECT_STREQ(r.store.reason, "wrong hardware target");
  EXPECT_FALSE(r.slot.begun);
}

TEST(Updater, DevImageWhenDevModeOffIsWrongChannel) {
  Rig r;
  ImageSpec s;
  s.channel = Channel::kDev;
  s.sig = "G2";
  EXPECT_EQ(r.Run(s), Outcome::kRejected);
  EXPECT_STREQ(r.store.reason, "wrong channel");
}

TEST(Updater, DevImageAcceptedInDevMode) {
  Rig r;
  r.board.dev_ota = true;
  ImageSpec s;
  s.channel = Channel::kDev;
  s.sig = "G2";
  s.build = 1;  // below the mark; dev ignores it
  EXPECT_EQ(r.Run(s), Outcome::kInstalled);
  EXPECT_EQ(r.store.pending.channel, Channel::kDev);
}

TEST(Updater, NotNewerThanMark) {
  Rig r;
  ImageSpec s;
  s.build = 5;
  EXPECT_EQ(r.Run(s), Outcome::kRejected);
  EXPECT_STREQ(r.store.reason, "not newer than mark");
}

TEST(Updater, DigestMismatchAbortsSlot) {
  Rig r;
  ImageSpec s;
  s.corrupt_digest = true;
  EXPECT_EQ(r.Run(s), Outcome::kRejected);
  EXPECT_TRUE(r.slot.begun);
  EXPECT_TRUE(r.slot.aborted);
  EXPECT_FALSE(r.slot.committed);
  EXPECT_STREQ(r.store.reason, "size or digest mismatch");
}

TEST(Updater, SkipsTheBuildAlreadyRunning) {
  Rig r;
  r.board.running_build = 10;
  EXPECT_EQ(r.Run({}), Outcome::kSkippedRunning);
  EXPECT_EQ(r.dl.calls, 0);
}

TEST(Updater, SizeMismatchWithOffer) {
  Rig r;
  EXPECT_EQ(r.Run({}, /*offer_size=*/499), Outcome::kRejected);
  EXPECT_STREQ(r.store.reason, "size or digest mismatch");
  EXPECT_FALSE(r.slot.begun);
}

TEST(Updater, ImageLargerThanSlotRejected) {
  Rig r;
  r.slot.cap = 100;
  EXPECT_EQ(r.Run({}), Outcome::kRejected);
  EXPECT_STREQ(r.store.reason, "size or digest mismatch");
}

TEST(Updater, TruncatedDownloadIsDownloadFailureNotInstall) {
  Rig r;
  r.dl.image = MakeImage({}, r.payload);
  r.dl.image.resize(r.dl.image.size() - 10);
  Updater u(&r.store, &r.dl, &r.sleeper, &r.slot, &r.verifier,
            &r.tried_build);
  OfferInfo o{10, static_cast<uint32_t>(r.payload.size()), "u"};
  EXPECT_EQ(u.Handle(r.board, o), Outcome::kDownloadFailed);
  EXPECT_FALSE(r.slot.committed);
  EXPECT_TRUE(r.slot.aborted);
  EXPECT_EQ(r.dl.calls, 3);
}

TEST(Updater, DownloadRetriesWithBackoffThenSucceeds) {
  Rig r;
  r.dl.fail_first = 2;
  EXPECT_EQ(r.Run({}), Outcome::kInstalled);
  EXPECT_EQ(r.dl.calls, 3);
  ASSERT_EQ(r.sleeper.waits.size(), 2u);
  EXPECT_EQ(r.sleeper.waits[0], 2000u);
  EXPECT_EQ(r.sleeper.waits[1], 4000u);
}

TEST(Updater, ThreeFailedDownloadsReportDownloadFailed) {
  Rig r;
  r.dl.fail_first = 99;
  EXPECT_EQ(r.Run({}), Outcome::kDownloadFailed);
  EXPECT_EQ(r.dl.calls, 3);
  EXPECT_EQ(r.store.result, Result::kDownloadFailed);
}

TEST(Updater, DevOffersRetryLikeProd) {
  Rig r;
  r.board.dev_ota = true;
  r.dl.fail_first = 99;
  ImageSpec s;
  s.channel = Channel::kDev;
  s.sig = "G2";
  EXPECT_EQ(r.Run(s), Outcome::kDownloadFailed);
  EXPECT_EQ(r.dl.calls, 3);
}

TEST(Updater, RolledBackBuildRetriedThreeTimesThenSkipped) {
  Rig r;
  r.store.tracker.RecordRollback(10);
  r.dl.fail_first = 99;  // keep it cheap: we only count gate passes
  for (int i = 0; i < 3; ++i) {
    EXPECT_EQ(r.Run({}), Outcome::kDownloadFailed);
  }
  int calls = r.dl.calls;
  EXPECT_EQ(r.Run({}), Outcome::kSkippedRollbackLimit);
  EXPECT_EQ(r.dl.calls, calls);  // no download at all
  ImageSpec next;
  next.build = 11;
  r.dl.fail_first = 0;
  EXPECT_EQ(r.Run(next), Outcome::kInstalled);  // different build resets
}

TEST(Updater, UnpromptedCheckStartsANewBuild) {
  Rig r;
  EXPECT_EQ(r.Run({}, 0, /*unprompted=*/true), Outcome::kInstalled);
}

TEST(Updater, UnpromptedCheckDoesNotRepeatAFailedOrRejectedBuild) {
  Rig r;
  r.dl.fail_first = 99;
  EXPECT_EQ(r.Run({}, 0, true), Outcome::kDownloadFailed);
  r.store.result = Result::kNone;
  EXPECT_EQ(r.Run({}, 0, true), Outcome::kSkippedAlreadyTried);
  EXPECT_EQ(r.dl.calls, 3);
  EXPECT_EQ(r.store.result, Result::kNone);  // nothing new to report
  EXPECT_EQ(r.Run({}), Outcome::kDownloadFailed);  // prompted still retries
  ImageSpec next;
  next.build = 11;
  r.dl.fail_first = 0;
  EXPECT_EQ(r.Run(next, 0, true), Outcome::kInstalled);
}

TEST(Updater, UnpromptedChecksDoNotSpendRollbackRetries) {
  Rig r;
  r.store.tracker.RecordRollback(10);
  for (int i = 0; i < 10; ++i) {
    EXPECT_EQ(r.Run({}, 0, true), Outcome::kSkippedAlreadyTried);
  }
  EXPECT_EQ(r.store.tracker.retries(), 0);
  EXPECT_EQ(r.dl.calls, 0);
}

TEST(PendingDecision, ProdMarkValidRaisesMark) {
  FakeStore st;
  ApplyPendingDecision(&st, {true, 12, Channel::kProd}, PendingVerify::Action::kMarkValid);
  EXPECT_EQ(st.mark, 12u);
  EXPECT_EQ(st.result, Result::kApplied);
  EXPECT_FALSE(st.pending.valid);
}

TEST(PendingDecision, DevMarkValidNeverRaisesMark) {
  FakeStore st;
  ApplyPendingDecision(&st, {true, 99, Channel::kDev}, PendingVerify::Action::kMarkValid);
  EXPECT_EQ(st.raise_calls, 0);
  EXPECT_EQ(st.result, Result::kApplied);
}

TEST(PendingDecision, RollbackRecordsBuildAndResultWithoutRaisingMark) {
  FakeStore st;
  ApplyPendingDecision(&st, {true, 12, Channel::kProd}, PendingVerify::Action::kRollback);
  EXPECT_EQ(st.raise_calls, 0);
  EXPECT_EQ(st.result, Result::kRolledBack);
  EXPECT_EQ(st.tracker.build(), 12u);
}

TEST(PendingVerify, MarksValidOnlyAfterClockTokenAndBroker) {
  PendingVerify p(true, 1000);
  EXPECT_EQ(p.Poll(2000), PendingVerify::Action::kNone);
  p.NoteClockSet();
  p.NoteTokenObtained();
  EXPECT_EQ(p.Poll(3000), PendingVerify::Action::kNone);
  p.NoteBrokerConnected();
  EXPECT_EQ(p.Poll(4000), PendingVerify::Action::kMarkValid);
  EXPECT_EQ(p.Poll(4001), PendingVerify::Action::kNone);
}

TEST(PendingVerify, RollsBackAtFiveMinutes) {
  PendingVerify p(true, 1000);
  p.NoteClockSet();
  p.NoteTokenObtained();  // broker never connects
  EXPECT_EQ(p.Poll(1000 + PendingVerify::kDeadlineMs - 1), PendingVerify::Action::kNone);
  EXPECT_EQ(p.Poll(1000 + PendingVerify::kDeadlineMs), PendingVerify::Action::kRollback);
  EXPECT_EQ(p.Poll(1000 + PendingVerify::kDeadlineMs + 1), PendingVerify::Action::kNone);
}

TEST(PendingVerify, NotPendingDoesNothing) {
  PendingVerify p(false, 0);
  EXPECT_EQ(p.Poll(10 * PendingVerify::kDeadlineMs), PendingVerify::Action::kNone);
}

}  // namespace
}  // namespace firmware::ota
