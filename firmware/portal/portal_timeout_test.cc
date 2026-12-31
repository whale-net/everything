#include "firmware/portal/portal_timeout.h"

#include <cstdint>

#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

constexpr uint32_t kMinuteMs = 60 * 1000;
constexpr uint32_t kTenMinutes = 10 * kMinuteMs;
constexpr uint32_t kThirtyMinutes = 30 * kMinuteMs;

TEST(PortalTimeout, ExpiresAtTenIdleMinutes) {
    PortalTimeout t;
    t.Start(1000);
    EXPECT_FALSE(t.Expired(1000));
    EXPECT_FALSE(t.Expired(1000 + kTenMinutes - 1));
    EXPECT_TRUE(t.Expired(1000 + kTenMinutes));
}

TEST(PortalTimeout, ActivityRestartsTheIdleWindow) {
    PortalTimeout t;
    t.Start(0);
    t.NoteActivity(9 * kMinuteMs);
    EXPECT_FALSE(t.Expired(19 * kMinuteMs - 1));
    EXPECT_TRUE(t.Expired(19 * kMinuteMs));
}

TEST(PortalTimeout, ExpiresAtThirtyMinutesDespiteActivity) {
    PortalTimeout t;
    t.Start(1000);
    for (uint32_t m = 1; m < 30; ++m) t.NoteActivity(1000 + m * kMinuteMs);
    t.NoteActivity(1000 + kThirtyMinutes - 1);
    EXPECT_FALSE(t.Expired(1000 + kThirtyMinutes - 1));
    t.NoteActivity(1000 + kThirtyMinutes);
    EXPECT_TRUE(t.Expired(1000 + kThirtyMinutes));
}

TEST(PortalTimeout, IdleWindowSurvivesCounterWraparound) {
    PortalTimeout t;
    const uint32_t start = UINT32_MAX - kMinuteMs;
    t.Start(start);
    EXPECT_FALSE(t.Expired(start + kTenMinutes - 1));
    EXPECT_TRUE(t.Expired(start + kTenMinutes));
}

TEST(PortalTimeout, HardLimitSurvivesCounterWraparound) {
    PortalTimeout t;
    const uint32_t start = UINT32_MAX - 15 * kMinuteMs;
    t.Start(start);
    for (uint32_t m = 5; m < 30; m += 5) t.NoteActivity(start + m * kMinuteMs);
    EXPECT_FALSE(t.Expired(start + kThirtyMinutes - 1));
    EXPECT_TRUE(t.Expired(start + kThirtyMinutes));
}

TEST(PortalTimeout, StartAgainResetsBothLimits) {
    PortalTimeout t;
    t.Start(0);
    const uint32_t again = 40 * kMinuteMs;
    EXPECT_TRUE(t.Expired(again));
    t.Start(again);
    EXPECT_FALSE(t.Expired(again + kTenMinutes - 1));
}

}  // namespace
}  // namespace firmware
