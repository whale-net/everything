#pragma once

#include <cstdint>

#include "firmware/button/button_gesture.h"
#include "firmware/led/led_pattern.h"
#include "firmware/mode/provisioning.h"

namespace firmware {

enum class Mode : uint8_t {
    kNormal,
    kProvisioning,
};

// Moves between modes on button gestures and on boot without stored Wi-Fi.
class ModeController {
 public:
    explicit ModeController(IProvisioning& provisioning)
        : provisioning_(provisioning) {}

    void Boot(uint32_t now_ms, bool has_wifi);

    // Call every loop with any new gesture. Returns true when the board must
    // restart.
    bool Update(uint32_t now_ms, ButtonGesture gesture);

    Mode mode() const { return mode_; }

    // Provisioning takes precedence over dev-update mode.
    LedPattern led_pattern(bool dev_ota) const;

 private:
    void EnterProvisioning(uint32_t now_ms);

    IProvisioning& provisioning_;
    Mode mode_ = Mode::kNormal;
};

}  // namespace firmware
