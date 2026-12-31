#include "firmware/portal/portal_timeout.h"

namespace firmware {

void PortalTimeout::Start(uint32_t now_ms) {
    entered_ms_ = now_ms;
    last_activity_ms_ = now_ms;
}

void PortalTimeout::NoteActivity(uint32_t now_ms) { last_activity_ms_ = now_ms; }

bool PortalTimeout::Expired(uint32_t now_ms) const {
    // Unsigned differences stay correct across counter wraparound.
    return now_ms - last_activity_ms_ >= kIdleMs ||
           now_ms - entered_ms_ >= kMaxMs;
}

}  // namespace firmware
