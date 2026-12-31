// Board config for the Elegoo ESP32 dev board — fully dynamic sensor config.
//
// Hardware: ArduinoI2CBus on the native I2C pins, with optional TCA9548A mux.
// No sensors are compiled in. Push a DeviceConfig proto to
// leaflab/<device_id>/config to declare what chips are wired.
//
// Mux channels are allocated on demand — no compile-time topology needed.
//
// Examples:
//   Direct:  {chip_type: CHIP_TYPE_BH1750, i2c_address: 0x23, name: "light"}
//   Via mux: {chip_type: CHIP_TYPE_SHT3X, i2c_address: 0x44,
//             mux_path: [{mux_address: 0x70, mux_channel: 2}], name: "temp"}

#include <Arduino.h>

#include "firmware/config/config_applier.h"
#include "firmware/config/config_store.h"
#include "firmware/credentials/attempt_monitor.h"
#include "firmware/credentials/broker_config.h"
#include "firmware/credentials/device_session.h"
#include "firmware/credentials/esp32_device_io.h"
#include "firmware/credentials/nvs_credentials.h"
#include "firmware/credentials/redact.h"
#include "firmware/device_id/efuse_device_id.h"
#include "firmware/i2c/arduino_i2c_bus.h"
#include "firmware/i2c/i2c_bus.h"
#include "firmware/mqtt/firmware_publisher.h"
#include "firmware/mqtt/nvs_update_state.h"
#include "firmware/network/esp32_platform.h"
#include "firmware/network/network_manager.h"
#include "firmware/portal/esp32_portal_store.h"
#include "firmware/sensor/sensor.h"
#include "pw_span/span.h"

// ── I2C bus + config ─────────────────────────────────────────────────────────

static firmware::ArduinoI2CBus bus;
static firmware::ConfigApplier config_applier(&bus, millis);
static firmware::ConfigStore   config_store;

firmware::II2CBus&        GetBus()           { return bus; }
firmware::ConfigApplier&  GetConfigApplier() { return config_applier; }
firmware::ConfigStore&    GetConfigStore()   { return config_store; }

pw::span<firmware::ISensor* const> GetSensors() {
    return GetConfigApplier().sensors();
}

// ── Network ───────────────────────────────────────────────────────────────────

// Provided by //firmware/network:esp32_platform
bool WiFiIsConnected();

static firmware::NVSCredentials     creds;
static bool                         creds_loaded = false;
static firmware::EfuseDeviceId      device_id("leaflab");
static firmware::NetworkManager*    net       = nullptr;
static firmware::FirmwarePublisher* publisher = nullptr;

static void EnsureCredsLoaded() {
    if (!creds_loaded) {
        creds_loaded = true;
        (void)creds.Load();
    }
}

const char* GetDeviceIdString() { return device_id.Get(); }

bool HasStoredWifi() {
    EnsureCredsLoaded();
    return creds.wifi_ssid()[0] != '\0';
}

// Broker endpoint for the current NVS contents, optionally with the one the
// last /v1/token returned. Host may point into creds or token; callers copy.
firmware::BrokerEndpoint ResolveMqttBroker(
    const firmware::deviceapi::TokenResponse* token) {
    EnsureCredsLoaded();
    firmware::BrokerSources s;
    s.nvs_has_host = creds.has_mqtt_host();
    s.nvs_host = creds.mqtt_host();
    s.nvs_has_port = creds.has_mqtt_port();
    s.nvs_port = creds.mqtt_port();
    s.nvs_has_tls = creds.has_mqtt_tls();
    s.nvs_tls = creds.mqtt_tls();
    if (token != nullptr) {
        s.token_has_host = token->has_mqtt_host;
        s.token_host = token->mqtt_host;
        s.token_has_port = token->has_mqtt_port;
        s.token_port = token->mqtt_port;
        s.token_has_tls = token->has_mqtt_tls;
        s.token_tls = token->mqtt_tls;
    }
    return firmware::ResolveBrokerEndpoint(s);
}

firmware::NetworkManager& GetNetwork() {
    if (net != nullptr) return *net;

    EnsureCredsLoaded();

    // Secrets never reach logs or publishes.
    firmware::GlobalRedactor().Add(creds.wifi_password());
    firmware::GlobalRedactor().Add(creds.mqtt_pass());

    WiFiInit(creds.wifi_ssid(), creds.wifi_password());

    static char lwt_topic[64];
    snprintf(lwt_topic, sizeof(lwt_topic), "leaflab/%s/status", device_id.Get());

    firmware::BrokerEndpoint broker = ResolveMqttBroker(nullptr);

    static firmware::NetworkManager::Config cfg;
    cfg.ssid        = creds.wifi_ssid();
    cfg.password    = creds.wifi_password();
    cfg.mqtt_host   = broker.host;
    cfg.mqtt_port   = broker.port;
    cfg.device_id   = device_id.Get();
    cfg.mqtt_user   = creds.mqtt_user()[0] != '\0' ? creds.mqtt_user() : nullptr;
    cfg.mqtt_pass   = creds.mqtt_pass()[0] != '\0' ? creds.mqtt_pass() : nullptr;
    cfg.lwt_topic   = lwt_topic;
    cfg.lwt_payload = "offline";
    cfg.mqtt_tls    = broker.tls;

    static firmware::NetworkManager local_net(cfg);
    net = &local_net;
    return *net;
}

// ── Device-api session (self-enrolment + per-board JWT login) ───────────────

static firmware::NvsIdentityStore identity_store;
static firmware::HardwareEntropy  entropy;
static firmware::Esp32PortalStore portal_store;
static firmware::NetworkAwareAttemptLog attempt_log(portal_store, &WiFiIsConnected);

firmware::ISettingsStore& GetSettingsStore() { return portal_store; }
firmware::IAttemptLog&    GetAttemptLog()    { return attempt_log; }

firmware::DeviceSession* GetDeviceSession() {
    EnsureCredsLoaded();
    static firmware::HttpsDeviceApiClient http(creds.api_host());
    static firmware::DeviceSession session(device_id.Get(), &identity_store,
                                           &http, &entropy, &attempt_log);
    static bool inited = false;
    if (!inited) {
        inited = true;
        if (creds.api_host()[0] == '\0') return nullptr;
        session.Init();
        firmware::GlobalRedactor().Add(session.credential());
        firmware::GlobalRedactor().Add(session.pending_credential());
        firmware::GlobalRedactor().Add(session.enrol_code());
        firmware::GlobalRedactor().Add(session.token().password);
    }
    return creds.api_host()[0] == '\0' ? nullptr : &session;
}

firmware::FirmwarePublisher& GetPublisher() {
    if (publisher != nullptr) return *publisher;
    static firmware::FirmwarePublisher local_pub(
        device_id, GetNetwork(), GetConfigApplier(), &GetConfigStore());
    static firmware::NvsUpdateState update_state;
    local_pub.SetReportSource(FIRMWARE_BUILD_NUMBER, FIRMWARE_HARDWARE_TARGET,
                              &update_state);
    publisher = &local_pub;
    return *publisher;
}
