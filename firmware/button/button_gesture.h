#pragma once

#include <cstdint>

namespace firmware {

enum class ButtonGesture : uint8_t {
    kNone,
    kShortPress,  // released before kLongPressMs
    kLongPress,   // held for kLongPressMs; reported once, while still held
};

// Classifies presses from periodic samples of a button's level. A button that
// is already down at the first sample is ignored until it has been released.
class ButtonGestureDetector {
 public:
    static constexpr uint32_t kDebounceMs = 30;
    static constexpr uint32_t kLongPressMs = 5000;

    ButtonGesture Update(uint32_t now_ms, bool pressed);
};

}  // namespace firmware
