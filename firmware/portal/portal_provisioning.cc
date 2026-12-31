#include "firmware/portal/portal_provisioning.h"

#include "pw_log/log.h"

namespace firmware {

void PortalProvisioning::Start(uint32_t now_ms) {
    timeout_.Start(now_ms);
    serving_ = false;
    if (!IsUsableHotspotPassword(password_)) {
        PW_LOG_WARN("Provisioning: no usable sticker password, no hotspot");
        return;
    }
    serving_ = hotspot_.Start(ssid_, password_);
    if (serving_) {
        PW_LOG_INFO("Provisioning mode: hotspot '%s' up", ssid_);
    } else {
        PW_LOG_ERROR("Provisioning: hotspot failed to start");
    }
}

bool PortalProvisioning::Poll(uint32_t now_ms) {
    if (!serving_) return false;
    if (hotspot_.Poll()) timeout_.NoteActivity(now_ms);
    return !timeout_.Expired(now_ms);
}

void PortalProvisioning::Stop() {
    if (serving_) hotspot_.Stop();
    serving_ = false;
}

}  // namespace firmware
