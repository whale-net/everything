#pragma once

#include <cstdint>

namespace firmware {

// When provisioning mode gives up: after a quiet spell, or after a hard limit
// regardless of activity. Safe across millisecond-counter wraparound.
class PortalTimeout {
 public:
    static constexpr uint32_t kIdleMs = 10 * 60 * 1000;
    static constexpr uint32_t kMaxMs = 30 * 60 * 1000;

    void Start(uint32_t now_ms);
    void NoteActivity(uint32_t now_ms);
    bool Expired(uint32_t now_ms) const;

 private:
    uint32_t entered_ms_ = 0;
    uint32_t last_activity_ms_ = 0;
};

}  // namespace firmware
