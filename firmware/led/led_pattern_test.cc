#include "firmware/led/led_pattern.h"

#include <cstdint>

#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

struct Shape {
    int flashes = 0;
    uint32_t lit_ms = 0;
};

// Rising edges and lit time over one 3 s window, common to all the patterns.
Shape Observe(LedPattern pattern) {
    Shape shape;
    bool was_lit = false;
    for (uint32_t t = 0; t < 3000; ++t) {
        const bool lit = LedLit(pattern, t);
        if (lit && !was_lit) ++shape.flashes;
        if (lit) ++shape.lit_ms;
        was_lit = lit;
    }
    return shape;
}

TEST(LedPattern, NormalIsOneShortFlashEveryThreeSeconds) {
    const Shape s = Observe(LedPattern::kNormal);
    EXPECT_EQ(s.flashes, 1);
    EXPECT_EQ(s.lit_ms, 100u);
    EXPECT_TRUE(LedLit(LedPattern::kNormal, 3000));
}

TEST(LedPattern, ProvisioningBlinksEvenlyTwoAndAHalfTimesASecond) {
    for (uint32_t t = 0; t < 2000; t += 400) {
        EXPECT_TRUE(LedLit(LedPattern::kProvisioning, t));
        EXPECT_TRUE(LedLit(LedPattern::kProvisioning, t + 199));
        EXPECT_FALSE(LedLit(LedPattern::kProvisioning, t + 200));
        EXPECT_FALSE(LedLit(LedPattern::kProvisioning, t + 399));
    }
}

TEST(LedPattern, DevUpdateIsADoubleFlashEveryOneAndAHalfSeconds) {
    const Shape s = Observe(LedPattern::kDevUpdate);
    EXPECT_EQ(s.flashes, 4);
    EXPECT_EQ(s.lit_ms, 400u);
    EXPECT_FALSE(LedLit(LedPattern::kDevUpdate, 200));
    EXPECT_TRUE(LedLit(LedPattern::kDevUpdate, 300));
}

}  // namespace
}  // namespace firmware
