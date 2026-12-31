#pragma once

#include <cstdint>

namespace firmware {

// One visibly distinct blink pattern per board mode.
enum class LedPattern : uint8_t {
    kNormal,        // one short flash every 3 s
    kProvisioning,  // even blink, 2.5 times a second
    kDevUpdate,     // double flash every 1.5 s
};

// Whether the LED is lit at now_ms while showing pattern.
bool LedLit(LedPattern pattern, uint32_t now_ms);

}  // namespace firmware
