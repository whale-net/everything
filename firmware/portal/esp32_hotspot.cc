#include "firmware/portal/esp32_hotspot.h"

#include <DNSServer.h>
#include <WebServer.h>
#include <WiFi.h>

#include "pw_log/log.h"

namespace firmware {
namespace {

class ServerForm final : public IFormFields {
 public:
    explicit ServerForm(WebServer& server) : server_(server) {}
    bool Get(const char* name, std::string* out) const override {
        if (!server_.hasArg(name)) return false;
        String v = server_.arg(name);
        out->assign(v.c_str(), v.length());
        return true;
    }

 private:
    WebServer& server_;
};

void SendPage(WebServer& server, const std::string& page) {
    server.sendHeader("Cache-Control", "no-store");
    server.send(200, "text/html", page.c_str());
}

}  // namespace

Esp32Hotspot::Esp32Hotspot(PortalContent& content) : content_(content) {}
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
    http_->on("/", [this] { SendPage(*http_, content_.Page()); });
    http_->on("/save", HTTP_POST, [this] {
        SendPage(*http_, content_.Submit(ServerForm(*http_)));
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
