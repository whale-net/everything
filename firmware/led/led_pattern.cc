#include "firmware/led/led_pattern.h"

namespace firmware {

bool LedLit(LedPattern pattern, uint32_t now_ms) {
    switch (pattern) {
        case LedPattern::kNormal:
            return now_ms % 3000 < 100;
        case LedPattern::kProvisioning:
            return now_ms % 400 < 200;
        case LedPattern::kDevUpdate: {
            const uint32_t t = now_ms % 1500;
            return t < 100 || (t >= 250 && t < 350);
        }
    }
    return false;
}

}  // namespace firmware
