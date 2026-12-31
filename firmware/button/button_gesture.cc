#include "firmware/button/button_gesture.h"

namespace firmware {

ButtonGesture ButtonGestureDetector::Update(uint32_t now_ms, bool pressed) {
    if (!seeded_) {
        seeded_ = true;
        raw_ = stable_ = ignoring_ = pressed;
        changed_ms_ = now_ms;
        return ButtonGesture::kNone;
    }
    if (pressed != raw_) {
        raw_ = pressed;
        changed_ms_ = now_ms;
    }
    if (raw_ != stable_ && now_ms - changed_ms_ >= kDebounceMs) {
        stable_ = raw_;
        if (stable_) {
            pressed_ms_ = changed_ms_;
            long_reported_ = false;
        } else if (ignoring_) {
            ignoring_ = false;
        } else if (!long_reported_) {
            return changed_ms_ - pressed_ms_ >= kLongPressMs
                       ? ButtonGesture::kLongPress
                       : ButtonGesture::kShortPress;
        }
    }
    // raw_ must still be down: a release being debounced is not a hold.
    if (stable_ && raw_ && !ignoring_ && !long_reported_ &&
        now_ms - pressed_ms_ >= kLongPressMs) {
        long_reported_ = true;
        return ButtonGesture::kLongPress;
    }
    return ButtonGesture::kNone;
}

}  // namespace firmware
