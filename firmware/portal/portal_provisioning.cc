#include "firmware/portal/portal_provisioning.h"

namespace firmware {

void PortalProvisioning::Start(uint32_t now_ms) {
    timeout_.Start(now_ms);
    serving_ = false;  // Scaffold: hotspot not yet started.
}

bool PortalProvisioning::Poll(uint32_t /*now_ms*/) { return serving_; }

void PortalProvisioning::Stop() {
    if (serving_) hotspot_.Stop();
    serving_ = false;
}

}  // namespace firmware
