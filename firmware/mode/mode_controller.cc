#include "firmware/mode/mode_controller.h"

namespace firmware {

void ModeController::Boot(uint32_t now_ms, bool has_wifi) {
    if (!has_wifi) EnterProvisioning(now_ms);
}

bool ModeController::Update(uint32_t now_ms, ButtonGesture gesture) {
    if (gesture == ButtonGesture::kShortPress) return true;
    if (gesture == ButtonGesture::kLongPress) EnterProvisioning(now_ms);
    if (mode_ == Mode::kProvisioning && !provisioning_.Poll(now_ms)) {
        provisioning_.Stop();
        mode_ = Mode::kNormal;
    }
    return false;
}

void ModeController::EnterProvisioning(uint32_t now_ms) {
    if (mode_ == Mode::kProvisioning) return;
    mode_ = Mode::kProvisioning;
    provisioning_.Start(now_ms);
}

LedPattern ModeController::led_pattern(bool dev_ota) const {
    if (mode_ == Mode::kProvisioning) return LedPattern::kProvisioning;
    return dev_ota ? LedPattern::kDevUpdate : LedPattern::kNormal;
}

}  // namespace firmware
