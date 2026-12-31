#pragma once

#include <cstdint>

#include "firmware/mode/provisioning.h"
#include "firmware/portal/hotspot.h"
#include "firmware/portal/portal_timeout.h"

namespace firmware {

// Provisioning mode: serves the hotspot until it times out. A board without a
// usable sticker password never opens one.
class PortalProvisioning final : public IProvisioning {
 public:
    // ssid and password must outlive this object. The password is a secret:
    // never log or publish it.
    PortalProvisioning(IHotspot& hotspot, const char* ssid,
                       const char* password)
        : hotspot_(hotspot), ssid_(ssid), password_(password) {}

    void Start(uint32_t now_ms) override;
    bool Poll(uint32_t now_ms) override;
    void Stop() override;

 private:
    IHotspot& hotspot_;
    const char* ssid_;
    const char* password_;
    PortalTimeout timeout_;
    bool serving_ = false;
};

}  // namespace firmware
