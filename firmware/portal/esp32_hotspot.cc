#include "firmware/portal/esp32_hotspot.h"

#include <DNSServer.h>
#include <WebServer.h>
#include <WiFi.h>

namespace firmware {

// Scaffold: no access point is opened yet.
bool Esp32Hotspot::Start(const char* /*ssid*/, const char* /*password*/) {
    return false;
}

bool Esp32Hotspot::Poll() { return false; }

void Esp32Hotspot::Stop() {}

}  // namespace firmware
