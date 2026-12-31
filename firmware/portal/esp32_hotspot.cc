#include "firmware/portal/esp32_hotspot.h"

#include <DNSServer.h>
#include <WebServer.h>
#include <WiFi.h>

#include "pw_log/log.h"

namespace firmware {
namespace {

constexpr char kPlaceholderPage[] =
    "<!doctype html><meta name=viewport content='width=device-width'>"
    "<title>Sensor board setup</title><h1>Sensor board setup</h1>"
    "<p>Settings are not available on this page yet.</p>";

}  // namespace

Esp32Hotspot::Esp32Hotspot() = default;
Esp32Hotspot::~Esp32Hotspot() = default;

bool Esp32Hotspot::Start(const char* ssid, const char* password) {
    // Never fall through to an open access point.
    if (!IsUsableHotspotPassword(password)) return false;
    // A station hunting for an absent network hops channels and drops hotspot
    // clients, so stop its automatic retries while the portal is up.
    if (WiFi.status() != WL_CONNECTED) {
        WiFi.setAutoReconnect(false);
        WiFi.disconnect();
    }
    if (!WiFi.mode(WIFI_AP_STA) || !WiFi.softAP(ssid, password)) {
        Stop();
        return false;
    }
    IPAddress ip = WiFi.softAPIP();

    dns_ = std::make_unique<DNSServer>();
    if (!dns_->start(53, "*", ip)) {
        // Phones will not pop the page up, but it is still reachable by IP.
        PW_LOG_WARN("Captive DNS failed to start");
    }

    http_ = std::make_unique<WebServer>(80);
    http_->addMiddleware([this](WebServer& server, Middleware::Callback next) {
        if (server.client().localIP() != WiFi.softAPIP()) {
            server.send(403);
            return true;
        }
        served_ = true;
        return next();
    });
    http_->on("/", [this] {
        http_->send(200, "text/html", kPlaceholderPage);
    });
    // Connectivity probes land here; the redirect makes phones open the page.
    http_->onNotFound([this] {
        http_->sendHeader("Location",
                          "http://" + WiFi.softAPIP().toString() + "/");
        http_->send(302, "text/plain", "");
    });
    http_->begin();
    served_ = false;
    return true;
}

bool Esp32Hotspot::Poll() {
    if (!http_) return false;
    http_->handleClient();
    bool active = served_ || WiFi.softAPgetStationNum() > 0;
    served_ = false;
    return active;
}

void Esp32Hotspot::Stop() {
    http_.reset();
    if (dns_) dns_->stop();
    dns_.reset();
    WiFi.softAPdisconnect(/*wifioff=*/true);
    WiFi.setAutoReconnect(true);
    if (WiFi.status() != WL_CONNECTED) WiFi.reconnect();
}

}  // namespace firmware
