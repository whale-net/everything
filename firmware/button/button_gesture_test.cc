#include "firmware/button/button_gesture.h"

#include <cstdint>

#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

constexpr uint32_t kSampleMs = 10;

// Samples a fake button line against a fake clock and tallies the gestures.
struct SampledButton {
    explicit SampledButton(uint32_t start_ms = 0) : now_ms(start_ms) {}

    // Holds the line at `pressed` for duration_ms, sampling every kSampleMs.
    void Hold(bool pressed, uint32_t duration_ms) {
        for (uint32_t t = 0; t < duration_ms; t += kSampleMs) {
            switch (detector.Update(now_ms, pressed)) {
                case ButtonGesture::kShortPress:
                    ++shorts;
                    break;
                case ButtonGesture::kLongPress:
                    ++longs;
                    break;
                case ButtonGesture::kNone:
                    break;
            }
            now_ms += kSampleMs;
        }
    }

    ButtonGestureDetector detector;
    uint32_t now_ms;
    int shorts = 0;
    int longs = 0;
};

TEST(ButtonGestureDetector, ShortPressIsReportedOnReleaseOnly) {
    SampledButton b;
    b.Hold(false, 100);
    b.Hold(true, 200);
    EXPECT_EQ(b.shorts, 0);
    b.Hold(false, 100);
    EXPECT_EQ(b.shorts, 1);
    EXPECT_EQ(b.longs, 0);
}

TEST(ButtonGestureDetector, ReleaseJustUnderFiveSecondsIsShort) {
    SampledButton b;
    b.Hold(false, 100);
    b.Hold(true, 4990);
    b.Hold(false, 100);
    EXPECT_EQ(b.shorts, 1);
    EXPECT_EQ(b.longs, 0);
}

TEST(ButtonGestureDetector, LongPressIsReportedAtFiveSecondsWhileHeld) {
    SampledButton b;
    b.Hold(false, 100);
    b.Hold(true, 5000);  // last sample is 4990 ms into the press
    EXPECT_EQ(b.longs, 0);
    b.Hold(true, kSampleMs);
    EXPECT_EQ(b.longs, 1);
    b.Hold(true, 10000);
    b.Hold(false, 100);
    EXPECT_EQ(b.longs, 1);
    EXPECT_EQ(b.shorts, 0);
}

TEST(ButtonGestureDetector, ReleaseAtFiveSecondsBetweenSamplesIsLong) {
    ButtonGestureDetector d;
    d.Update(0, false);
    d.Update(100, true);
    d.Update(140, true);
    EXPECT_EQ(d.Update(5100, false), ButtonGesture::kNone);
    EXPECT_EQ(d.Update(5130, false), ButtonGesture::kLongPress);
}

TEST(ButtonGestureDetector, BounceShorterThanDebounceIsIgnored) {
    SampledButton b;
    b.Hold(false, 100);
    b.Hold(true, 20);
    b.Hold(false, 100);
    EXPECT_EQ(b.shorts, 0);
    EXPECT_EQ(b.longs, 0);
}

TEST(ButtonGestureDetector, BouncyEdgesMakeOnePress) {
    SampledButton b;
    b.Hold(false, 100);
    b.Hold(true, 10);
    b.Hold(false, 10);
    b.Hold(true, 200);
    b.Hold(false, 10);
    b.Hold(true, 10);
    b.Hold(false, 100);
    EXPECT_EQ(b.shorts, 1);
    EXPECT_EQ(b.longs, 0);
}

TEST(ButtonGestureDetector, ReleaseStillDebouncingAtFiveSecondsIsNotAHold) {
    SampledButton b;
    b.Hold(false, 100);
    b.Hold(true, 4990);
    b.Hold(false, 100);  // the 5 s mark passes while the release debounces
    EXPECT_EQ(b.longs, 0);
    EXPECT_EQ(b.shorts, 1);
}

TEST(ButtonGestureDetector, ButtonDownAtFirstSampleIsIgnoredUntilReleased) {
    SampledButton b;
    b.Hold(true, 8000);
    b.Hold(false, 100);
    EXPECT_EQ(b.shorts, 0);
    EXPECT_EQ(b.longs, 0);
    b.Hold(true, 200);
    b.Hold(false, 100);
    EXPECT_EQ(b.shorts, 1);
}

TEST(ButtonGestureDetector, PressesSpanningClockWraparoundAreTimedCorrectly) {
    SampledButton b(UINT32_MAX - 1000);
    b.Hold(false, 100);
    b.Hold(true, 2000);
    b.Hold(false, 100);
    EXPECT_EQ(b.shorts, 1);
    EXPECT_EQ(b.longs, 0);

    SampledButton held(UINT32_MAX - 1000);
    held.Hold(false, 100);
    held.Hold(true, 6000);
    EXPECT_EQ(held.longs, 1);
}

}  // namespace
}  // namespace firmware
