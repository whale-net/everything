#include "firmware/portal/portal_provisioning.h"

#include <cstdint>
#include <string>

#include "firmware/mode/mode_controller.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

constexpr uint32_t kMinuteMs = 60 * 1000;

class FakeHotspot final : public IHotspot {
 public:
    bool Start(const char* ssid, const char* password) override {
        ++starts;
        started_ssid = ssid;
        started_password = password;
        return start_ok;
    }
    bool Poll() override {
        ++polls;
        return active;
    }
    void Stop() override { ++stops; }

    bool start_ok = true;
    bool active = false;
    int starts = 0;
    int polls = 0;
    int stops = 0;
    std::string started_ssid;
    std::string started_password;
};

TEST(PortalProvisioning, StartsHotspotWithSsidAndStickerPassword) {
    FakeHotspot hotspot;
    PortalProvisioning portal(hotspot, "board-ssid", "sticker-pass");
    portal.Start(0);
    EXPECT_EQ(hotspot.starts, 1);
    EXPECT_EQ(hotspot.started_ssid, "board-ssid");
    EXPECT_EQ(hotspot.started_password, "sticker-pass");
}

TEST(PortalProvisioning, UnusablePasswordNeverOpensAHotspot) {
    const std::string too_long(kMaxHotspotPasswordLen + 1, 'a');
    const char* cases[] = {nullptr, "", "1234567", too_long.c_str()};
    for (const char* password : cases) {
        FakeHotspot hotspot;
        PortalProvisioning portal(hotspot, "board-ssid", password);
        portal.Start(0);
        EXPECT_FALSE(portal.Poll(1));
        portal.Stop();
        EXPECT_EQ(hotspot.starts, 0);
        EXPECT_EQ(hotspot.polls, 0);
        EXPECT_EQ(hotspot.stops, 0);
    }
}

TEST(PortalProvisioning, PasswordLengthBoundsAreAccepted) {
    const std::string shortest(kMinHotspotPasswordLen, 'a');
    const std::string longest(kMaxHotspotPasswordLen, 'a');
    for (const std::string& password : {shortest, longest}) {
        FakeHotspot hotspot;
        PortalProvisioning portal(hotspot, "board-ssid", password.c_str());
        portal.Start(0);
        EXPECT_EQ(hotspot.starts, 1);
    }
}

TEST(PortalProvisioning, HotspotStartFailureEndsProvisioning) {
    FakeHotspot hotspot;
    hotspot.start_ok = false;
    PortalProvisioning portal(hotspot, "board-ssid", "sticker-pass");
    portal.Start(0);
    EXPECT_FALSE(portal.Poll(1));
    EXPECT_EQ(hotspot.polls, 0);
    portal.Stop();
    EXPECT_EQ(hotspot.stops, 0);
}

TEST(PortalProvisioning, GivesUpAfterTenIdleMinutes) {
    FakeHotspot hotspot;
    PortalProvisioning portal(hotspot, "board-ssid", "sticker-pass");
    portal.Start(500);
    EXPECT_TRUE(portal.Poll(500 + 10 * kMinuteMs - 1));
    EXPECT_FALSE(portal.Poll(500 + 10 * kMinuteMs));
}

TEST(PortalProvisioning, ClientActivityExtendsUntilTheHardLimit) {
    FakeHotspot hotspot;
    PortalProvisioning portal(hotspot, "board-ssid", "sticker-pass");
    portal.Start(0);
    hotspot.active = true;
    for (uint32_t m = 9; m < 30; m += 9) {
        EXPECT_TRUE(portal.Poll(m * kMinuteMs));
    }
    EXPECT_TRUE(portal.Poll(30 * kMinuteMs - 1));
    EXPECT_FALSE(portal.Poll(30 * kMinuteMs));
}

TEST(PortalProvisioning, StopStopsTheHotspotOnce) {
    FakeHotspot hotspot;
    PortalProvisioning portal(hotspot, "board-ssid", "sticker-pass");
    portal.Start(0);
    portal.Stop();
    portal.Stop();
    EXPECT_EQ(hotspot.stops, 1);
    EXPECT_FALSE(portal.Poll(1));
}

TEST(PortalProvisioning, IdleTimeoutReturnsTheBoardToNormal) {
    FakeHotspot hotspot;
    PortalProvisioning portal(hotspot, "board-ssid", "sticker-pass");
    ModeController mode(portal);
    mode.Boot(0, /*has_wifi=*/false);
    EXPECT_FALSE(mode.Update(10 * kMinuteMs - 1, ButtonGesture::kNone));
    EXPECT_EQ(mode.mode(), Mode::kProvisioning);
    EXPECT_FALSE(mode.Update(10 * kMinuteMs, ButtonGesture::kNone));
    EXPECT_EQ(mode.mode(), Mode::kNormal);
    EXPECT_EQ(hotspot.stops, 1);
}

TEST(PortalProvisioning, ReenteringGetsAFreshTimeout) {
    FakeHotspot hotspot;
    PortalProvisioning portal(hotspot, "board-ssid", "sticker-pass");
    ModeController mode(portal);
    mode.Boot(0, /*has_wifi=*/false);
    mode.Update(10 * kMinuteMs, ButtonGesture::kNone);
    mode.Update(40 * kMinuteMs, ButtonGesture::kLongPress);
    EXPECT_EQ(mode.mode(), Mode::kProvisioning);
    EXPECT_EQ(hotspot.starts, 2);
    mode.Update(50 * kMinuteMs - 1, ButtonGesture::kNone);
    EXPECT_EQ(mode.mode(), Mode::kProvisioning);
}

}  // namespace
}  // namespace firmware
