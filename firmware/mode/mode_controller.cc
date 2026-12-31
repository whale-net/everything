#include "firmware/mode/mode_controller.h"

namespace firmware {

void ModeController::Boot(uint32_t /*now_ms*/, bool /*has_wifi*/) {}

bool ModeController::Update(uint32_t /*now_ms*/, bool /*button_pressed*/) {
    return false;
}

LedPattern ModeController::led_pattern(bool /*dev_ota*/) const {
    return LedPattern::kNormal;
}

}  // namespace firmware
