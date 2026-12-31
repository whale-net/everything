#include "firmware/mode/mode_controller.h"

#include <cstdint>

#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

class FakeProvisioning final : public IProvisioning {
 public:
    void Start(uint32_t now_ms) override {
        ++starts;
        started_ms = now_ms;
    }
    bool Poll(uint32_t now_ms) override {
        ++polls;
        polled_ms = now_ms;
        return active;
    }
    void Stop() override { ++stops; }

    bool active = true;
    int starts = 0;
    int polls = 0;
    int stops = 0;
    uint32_t started_ms = 0;
    uint32_t polled_ms = 0;
};

TEST(ModeController, BootWithStoredWifiStaysNormal) {
    FakeProvisioning p;
    ModeController mode(p);
    mode.Boot(100, /*has_wifi=*/true);
    EXPECT_FALSE(mode.Update(200, ButtonGesture::kNone));
    EXPECT_EQ(mode.mode(), Mode::kNormal);
    EXPECT_EQ(p.starts, 0);
    EXPECT_EQ(p.polls, 0);
}

TEST(ModeController, BootWithoutWifiEntersProvisioningWithNoPress) {
    FakeProvisioning p;
    ModeController mode(p);
    mode.Boot(100, /*has_wifi=*/false);
    EXPECT_EQ(mode.mode(), Mode::kProvisioning);
    EXPECT_EQ(p.starts, 1);
    EXPECT_EQ(p.started_ms, 100u);
}

TEST(ModeController, ShortPressAsksForRestartWithoutProvisioning) {
    FakeProvisioning p;
    ModeController mode(p);
    EXPECT_TRUE(mode.Update(100, ButtonGesture::kShortPress));
    EXPECT_EQ(mode.mode(), Mode::kNormal);
    EXPECT_EQ(p.starts, 0);
}

TEST(ModeController, LongPressEntersProvisioningOnce) {
    FakeProvisioning p;
    ModeController mode(p);
    EXPECT_FALSE(mode.Update(5000, ButtonGesture::kLongPress));
    EXPECT_EQ(mode.mode(), Mode::kProvisioning);
    EXPECT_FALSE(mode.Update(12000, ButtonGesture::kLongPress));
    EXPECT_EQ(p.starts, 1);
    EXPECT_EQ(p.started_ms, 5000u);
    EXPECT_EQ(p.polled_ms, 12000u);
}

TEST(ModeController, ShortPressDuringProvisioningRestarts) {
    FakeProvisioning p;
    ModeController mode(p);
    mode.Boot(0, /*has_wifi=*/false);
    EXPECT_TRUE(mode.Update(100, ButtonGesture::kShortPress));
}

TEST(ModeController, FinishedProvisioningStopsAndReturnsToNormal) {
    FakeProvisioning p;
    ModeController mode(p);
    mode.Boot(0, /*has_wifi=*/false);
    EXPECT_FALSE(mode.Update(100, ButtonGesture::kNone));
    EXPECT_EQ(mode.mode(), Mode::kProvisioning);
    EXPECT_EQ(p.stops, 0);

    p.active = false;
    EXPECT_FALSE(mode.Update(200, ButtonGesture::kNone));
    EXPECT_EQ(mode.mode(), Mode::kNormal);
    EXPECT_EQ(p.stops, 1);

    mode.Update(300, ButtonGesture::kNone);
    EXPECT_EQ(p.stops, 1);

    p.active = true;
    mode.Update(400, ButtonGesture::kLongPress);
    EXPECT_EQ(mode.mode(), Mode::kProvisioning);
    EXPECT_EQ(p.starts, 2);
}

TEST(ModeController, LedPatternFollowsModeAndDevUpdateFlag) {
    FakeProvisioning p;
    ModeController mode(p);
    EXPECT_EQ(mode.led_pattern(false), LedPattern::kNormal);
    EXPECT_EQ(mode.led_pattern(true), LedPattern::kDevUpdate);
    mode.Update(0, ButtonGesture::kLongPress);
    EXPECT_EQ(mode.led_pattern(false), LedPattern::kProvisioning);
    EXPECT_EQ(mode.led_pattern(true), LedPattern::kProvisioning);
}

}  // namespace
}  // namespace firmware
