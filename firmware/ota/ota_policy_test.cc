#include "firmware/ota/ota_policy.h"

#include "pw_unit_test/framework.h"

namespace firmware::ota {
namespace {

BoardState Board(uint32_t mark = 5, bool dev = false) {
  BoardState b;
  b.hardware_target = "esp32-elegoo";
  b.anti_rollback_mark = mark;
  b.dev_ota = dev;
  return b;
}

Offer GoodProd(uint32_t build = 6) {
  Offer o;
  o.hardware_target = "esp32-elegoo";
  o.channel = Channel::kProd;
  o.build_number = build;
  o.signature_ok = true;
  o.size_digest_ok = true;
  return o;
}

TEST(Evaluate, AcceptsNewerProd) {
  EXPECT_EQ(Evaluate(Board(), GoodProd()), Verdict::kAccept);
}

TEST(Evaluate, WrongHardwareTarget) {
  Offer o = GoodProd();
  o.hardware_target = "esp32-other";
  EXPECT_EQ(Evaluate(Board(), o), Verdict::kWrongHardwareTarget);
}

TEST(Evaluate, BadSignature) {
  Offer o = GoodProd();
  o.signature_ok = false;
  EXPECT_EQ(Evaluate(Board(), o), Verdict::kBadSignature);
}

TEST(Evaluate, DevImageWithoutDevModeIsWrongChannel) {
  Offer o = GoodProd();
  o.channel = Channel::kDev;
  EXPECT_EQ(Evaluate(Board(5, false), o), Verdict::kWrongChannel);
}

TEST(Evaluate, DevImageAcceptedInDevModeRegardlessOfMark) {
  Offer o = GoodProd(1);  // below the mark
  o.channel = Channel::kDev;
  EXPECT_EQ(Evaluate(Board(5, true), o), Verdict::kAccept);
}

TEST(Evaluate, NotNewerThanMarkEqualAndLower) {
  EXPECT_EQ(Evaluate(Board(5), GoodProd(5)), Verdict::kNotNewer);
  EXPECT_EQ(Evaluate(Board(5), GoodProd(4)), Verdict::kNotNewer);
}

TEST(Evaluate, SizeDigestMismatch) {
  Offer o = GoodProd();
  o.size_digest_ok = false;
  EXPECT_EQ(Evaluate(Board(), o), Verdict::kSizeOrDigestMismatch);
}

TEST(Evaluate, DevModeStillRequiresProdBuildToBeNewer) {
  EXPECT_EQ(Evaluate(Board(5, true), GoodProd(5)), Verdict::kNotNewer);
}

TEST(Mark, OnlyProdRaisesMark) {
  EXPECT_TRUE(RaisesMark(Channel::kProd));
  EXPECT_FALSE(RaisesMark(Channel::kDev));
}

TEST(Backoff, ThreeAttemptsExponential) {
  EXPECT_EQ(DownloadBackoffMs(1), 0u);
  EXPECT_EQ(DownloadBackoffMs(2), 2000u);
  EXPECT_EQ(DownloadBackoffMs(3), 4000u);
  EXPECT_EQ(DownloadBackoffMs(4), 0u);
}

TEST(RollbackTracker, ThreeRetriesThenBlockedUntilDifferentBuild) {
  RollbackTracker t;
  t.RecordRollback(7);
  EXPECT_TRUE(t.MayAttempt(7));
  EXPECT_TRUE(t.MayAttempt(7));
  EXPECT_TRUE(t.MayAttempt(7));
  EXPECT_FALSE(t.MayAttempt(7));
  EXPECT_FALSE(t.MayAttempt(7));
  EXPECT_TRUE(t.MayAttempt(8));  // different build offered
}

TEST(RollbackTracker, RepeatRollbackKeepsCount) {
  RollbackTracker t;
  t.RecordRollback(7);
  EXPECT_TRUE(t.MayAttempt(7));
  t.RecordRollback(7);  // retried build rolled back again
  EXPECT_EQ(t.retries(), 1);
  EXPECT_TRUE(t.MayAttempt(7));
  EXPECT_TRUE(t.MayAttempt(7));
  EXPECT_FALSE(t.MayAttempt(7));
}

}  // namespace
}  // namespace firmware::ota
