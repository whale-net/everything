#pragma once

#include <cstdint>

namespace firmware {

// One visibly distinct blink pattern per board mode.
enum class LedPattern : uint8_t {
    kNormal,
    kProvisioning,
    kDevUpdate,
};

// Whether the LED is lit at now_ms while showing pattern.
bool LedLit(LedPattern pattern, uint32_t now_ms);

}  // namespace firmware
