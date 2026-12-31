#include "firmware/button/button_gesture.h"

namespace firmware {

ButtonGesture ButtonGestureDetector::Update(uint32_t /*now_ms*/, bool /*pressed*/) {
    return ButtonGesture::kNone;
}

}  // namespace firmware
