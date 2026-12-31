#pragma once

#include "firmware/portal/hotspot.h"

namespace firmware {

// SoftAP with a catch-all DNS server and an HTTP server, so phones open the
// portal by themselves.
class Esp32Hotspot final : public IHotspot {
 public:
    bool Start(const char* ssid, const char* password) override;
    bool Poll() override;
    void Stop() override;
};

}  // namespace firmware
