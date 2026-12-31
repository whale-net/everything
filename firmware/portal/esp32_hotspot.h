#pragma once

#include <memory>

#include "firmware/portal/hotspot.h"
#include "firmware/portal/portal_page.h"

class DNSServer;
class WebServer;

namespace firmware {

// SoftAP with a catch-all DNS server and an HTTP server, so phones open the
// portal by themselves. HTTP is answered only on the hotspot's own address,
// never to the station network.
class Esp32Hotspot final : public IHotspot {
 public:
    // content must outlive this object.
    explicit Esp32Hotspot(PortalContent& content);
    ~Esp32Hotspot() override;

    bool Start(const char* ssid, const char* password) override;
    bool Poll() override;
    void Stop() override;

 private:
    PortalContent& content_;
    std::unique_ptr<DNSServer> dns_;
    std::unique_ptr<WebServer> http_;
    bool served_ = false;
};

}  // namespace firmware
