#include "firmware/network/token_schedule.h"

#include "pw_unit_test/framework.h"

namespace firmware::network {
namespace {

TEST(TokenSchedule, DueBeforeFirstToken) {
  TokenSchedule s;
  EXPECT_TRUE(s.Due(0));
}

TEST(TokenSchedule, RenewsAtEightyPercent) {
  TokenSchedule s;
  s.OnSuccess(1000, 100);  // 100 s lifetime
  EXPECT_FALSE(s.Due(1000 + 79'999));
  EXPECT_TRUE(s.Due(1000 + 80'000));
  EXPECT_FALSE(s.Expired(1000 + 99'999));
  EXPECT_TRUE(s.Expired(1000 + 100'000));
}

TEST(TokenSchedule, WrapSafe) {
  TokenSchedule s;
  uint32_t now = 0xFFFFFFFFu - 10'000;
  s.OnSuccess(now, 100);
  EXPECT_FALSE(s.Due(now + 79'999));
  EXPECT_TRUE(s.Due(now + 80'000));
}

TEST(TokenSchedule, RetryBacksOffAndCaps) {
  TokenSchedule s;
  uint32_t t = 0;
  uint32_t expect[] = {5'000, 10'000, 20'000, 40'000, 80'000, 160'000,
                       300'000, 300'000};
  for (uint32_t e : expect) {
    s.OnFailure(t);
    EXPECT_FALSE(s.Due(t + e - 1));
    EXPECT_TRUE(s.Due(t + e));
    t += e;
  }
}

TEST(TokenSchedule, RecoversWithin15MinutesOfServiceReturn) {
  TokenSchedule s;
  s.OnSuccess(0, 60);
  uint32_t t = 48'000;
  // Service down for hours: failures every retry.
  while (t < 6 * 3600 * 1000u) {
    ASSERT_TRUE(s.Due(t));
    s.OnFailure(t);
    t += TokenSchedule::kRetryMaxMs;
  }
  // Service returns; next attempt is at most one capped interval away.
  uint32_t returned = t - 1;
  uint32_t attempt = returned;
  while (!s.Due(attempt)) attempt += 1000;
  EXPECT_LE(attempt - returned, TokenSchedule::kRetryMaxMs);
  EXPECT_LT(TokenSchedule::kRetryMaxMs, 15u * 60'000);
}

TEST(TokenSchedule, SuccessClearsFailures) {
  TokenSchedule s;
  s.OnFailure(0);
  s.OnFailure(5000);
  s.OnSuccess(20'000, 3600);
  EXPECT_EQ(s.consecutive_failures(), 0u);
}

}  // namespace
}  // namespace firmware::network
