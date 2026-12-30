// ESP32 platform hook implementations for NetworkManager.
//
// WiFiClient and PubSubClient are owned here and hidden from application code.
// Applications depend on //firmware/network:esp32_platform and get the 6
// platform hooks (WiFiIsConnected, WiFiConnect, MQTTConnect, MQTTIsConnected,
// MQTTPublish, MQTTLoop) for free — no PubSubClient.h or WiFi.h needed.
//
// TLS: when MQTTConnect is called with tls=true, the WiFiClientSecure transport
// is used, verified against the two compiled-in roots (trust_anchors.h) and only
// after SNTP has set the clock. Without a valid clock the connect is refused.

#include "firmware/network/esp32_platform.h"

#include <PubSubClient.h>
#include <WiFi.h>
#include <WiFiClientSecure.h>
#include <time.h>
#include "firmware/network/tls_gate.h"
#include "firmware/network/trust_anchors.h"
#include "pw_log/log.h"

namespace {
char g_roots[4096];

firmware::network::TlsGate g_gate({
    [] { configTime(0, 0, "pool.ntp.org", "time.google.com"); },
    [] { return static_cast<int64_t>(time(nullptr)); },
});
}  // namespace

static WiFiClient        plain_client;
static WiFiClientSecure  tls_client;
static PubSubClient      mqtt_plain(plain_client);
static PubSubClient      mqtt_tls_client(tls_client);
static PubSubClient*     g_mqtt = &mqtt_plain;

static const char* g_ssid     = nullptr;
static const char* g_password = nullptr;

void WiFiInit(const char* ssid, const char* password) {
    g_ssid     = ssid;
    g_password = password;
    WiFi.mode(WIFI_STA);
    WiFi.setAutoReconnect(true);
    WiFi.begin(ssid, password);
    PW_LOG_INFO("WiFi: connecting to '%s'...", ssid);
}

bool WiFiIsConnected() {
    static bool s_was_connected = false;
    bool connected = WiFi.status() == WL_CONNECTED;
    if (connected && !s_was_connected) {
        PW_LOG_INFO("WiFi: connected — IP %s", WiFi.localIP().toString().c_str());
    } else if (!connected && s_was_connected) {
        PW_LOG_WARN("WiFi: lost connection");
    }
    s_was_connected = connected;
    return connected;
}

// Re-triggers association if not connected.  Called by NetworkManager when
// transitioning to kConnecting.  setAutoReconnect(true) handles most cases,
// but an explicit begin() speeds up recovery after a long disconnect.
void WiFiConnect() {
    if (WiFi.status() != WL_CONNECTED && g_ssid) {
        WiFi.begin(g_ssid, g_password);
    }
}

bool MQTTConnect(const char* host, uint16_t port, const char* id,
                 const char* user, const char* pass,
                 const char* lwt_topic, const char* lwt_payload,
                 bool tls) {
    static bool s_tls_active = false;
    if (tls) {
        if (!g_gate.ClockReady()) {
            PW_LOG_WARN("MQTT: TLS deferred, clock not yet set by SNTP");
            return false;
        }
        if (firmware::network::ConcatenatedTrustAnchors(
                g_roots, sizeof(g_roots)) == 0) {
            PW_LOG_ERROR("MQTT: trust anchors do not fit buffer");
            return false;
        }
        tls_client.stop();  // force clean state before each attempt
        tls_client.setCACert(g_roots);
        g_mqtt = &mqtt_tls_client;
        if (!s_tls_active) {
            PW_LOG_INFO("MQTT: using verified TLS (ISRG Root X1 + YR)");
            s_tls_active = true;
        }
    } else {
        g_mqtt = &mqtt_plain;
        s_tls_active = false;
    }
    // CONNECT carries the JWT (~850 B) plus username, client id and will;
    // the rest is headroom for config pushes.
    g_mqtt->setBufferSize(1536);
    g_mqtt->setServer(host, port);
    bool ok;
    if (lwt_topic != nullptr && lwt_topic[0] != '\0') {
        ok = g_mqtt->connect(id, user, pass,
                             lwt_topic, /*qos=*/0, /*retain=*/true,
                             lwt_payload);
    } else {
        ok = g_mqtt->connect(id, user, pass);
    }
    if (!ok) {
        PW_LOG_WARN("MQTT: connect failed, state=%d", g_mqtt->state());
    }
    return ok;
}

bool MQTTIsConnected() { return g_mqtt->connected(); }

bool MQTTPublish(const char* topic, const char* payload) {
    return g_mqtt->publish(topic, payload);
}

bool MQTTPublishBinary(const char* topic, const uint8_t* data, size_t len,
                        bool retained) {
    return g_mqtt->publish(topic, data, static_cast<unsigned int>(len),
                           retained);
}

void MQTTDisconnect() { g_mqtt->disconnect(); }

void MQTTLoop() { g_mqtt->loop(); }

static void (*g_mqtt_cb)(const char*, const uint8_t*, size_t) = nullptr;

// Adapter: PubSubClient callback is (char*, byte*, unsigned int).
// byte* is uint8_t* on Arduino; unsigned int vs size_t is safe to widen.
static void mqtt_callback_adapter(char* topic, byte* payload,
                                   unsigned int length) {
    if (g_mqtt_cb) {
        g_mqtt_cb(topic, payload, static_cast<size_t>(length));
    }
}

bool MQTTSubscribe(const char* topic) {
    return g_mqtt->subscribe(topic, /*qos=*/0);
}

void MQTTSetCallback(void (*cb)(const char*, const uint8_t*, size_t)) {
    g_mqtt_cb = cb;
    // Registration precedes connect, which may select either client.
    mqtt_plain.setCallback(mqtt_callback_adapter);
    mqtt_tls_client.setCallback(mqtt_callback_adapter);
}

uint32_t PlatformNowMs() { return millis(); }

int64_t PlatformEpochSec() {
    if (!g_gate.ClockReady()) return 0;  // starts SNTP on first call
    int64_t now = static_cast<int64_t>(time(nullptr));
    return now >= firmware::network::kMinValidEpochSec ? now : 0;
}
