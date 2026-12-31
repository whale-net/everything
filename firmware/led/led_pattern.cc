#include "firmware/led/led_pattern.h"

namespace firmware {

bool LedLit(LedPattern /*pattern*/, uint32_t /*now_ms*/) {
    return false;
}

}  // namespace firmware
