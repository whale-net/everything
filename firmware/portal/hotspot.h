#pragma once

#include <cstddef>
#include <cstring>

namespace firmware {

// WPA2-PSK passphrase bounds; anything else would give an open or failed AP.
inline constexpr size_t kMinHotspotPasswordLen = 8;
inline constexpr size_t kMaxHotspotPasswordLen = 63;

inline bool IsUsableHotspotPassword(const char* password) {
    if (password == nullptr) return false;
    size_t n = std::strlen(password);
    return n >= kMinHotspotPasswordLen && n <= kMaxHotspotPasswordLen;
}

// The radio and servers behind provisioning mode.
class IHotspot {
 public:
    virtual ~IHotspot() = default;

    // Brings up a WPA2-protected access point and its captive portal.
    virtual bool Start(const char* ssid, const char* password) = 0;
    // Services DNS and HTTP. Returns true if a station is associated or a
    // request was served since the last call.
    virtual bool Poll() = 0;
    virtual void Stop() = 0;
};

}  // namespace firmware
