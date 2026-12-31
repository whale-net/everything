#pragma once

#include <cstdint>

namespace firmware {

// What the board does while in provisioning mode.
class IProvisioning {
 public:
    virtual ~IProvisioning() = default;

    virtual void Start(uint32_t now_ms) = 0;
    // Returns false once provisioning is over and the board should resume.
    virtual bool Poll(uint32_t now_ms) = 0;
    virtual void Stop() = 0;
};

}  // namespace firmware
