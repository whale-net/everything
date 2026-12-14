#include <cstring>

#include "firmware/network/tls_gate.h"
#include "firmware/network/trust_anchors.h"
#include "pw_unit_test/framework.h"

namespace firmware::network {
namespace {

TEST(TrustAnchors, ExactlyTwoRootsInOrder) {
  const TrustAnchor* a = TrustAnchors();
  EXPECT_STREQ(a[0].name, "ISRG Root X1");
  EXPECT_STREQ(a[1].name, "ISRG Root YR");
  for (size_t i = 0; i < kTrustAnchorCount; ++i) {
    EXPECT_EQ(std::strncmp(a[i].pem, "-----BEGIN CERTIFICATE-----", 27), 0);
    EXPECT_EQ(std::strlen(a[i].pem) + 1, a[i].len);
    // One cert per slot: never a bundle.
    EXPECT_EQ(std::strstr(a[i].pem + 27, "BEGIN CERTIFICATE"), nullptr);
  }
}

TEST(TrustAnchors, ConcatenationHoldsBothAndRejectsSmallBuffer) {
  char buf[4096];
  size_t n = ConcatenatedTrustAnchors(buf, sizeof(buf));
  ASSERT_GT(n, 0u);
  EXPECT_EQ(std::strlen(buf) + 1, n);
  EXPECT_EQ(ConcatenatedTrustAnchors(buf, 100), 0u);
  EXPECT_EQ(ConcatenatedTrustAnchors(nullptr, 4096), 0u);
}

int g_sntp_starts;
int64_t g_now;

TEST(TlsGate, BlocksUntilClockSetAndStartsSntpOnce) {
  g_sntp_starts = 0;
  g_now = 5;  // Pre-sync epoch.
  TlsGate gate({[] { ++g_sntp_starts; }, [] { return g_now; }});
  EXPECT_FALSE(gate.ClockReady());
  EXPECT_FALSE(gate.ClockReady());
  g_now = kMinValidEpochSec + 1000;
  EXPECT_TRUE(gate.ClockReady());
  EXPECT_EQ(g_sntp_starts, 1);
}

}  // namespace
}  // namespace firmware::network
