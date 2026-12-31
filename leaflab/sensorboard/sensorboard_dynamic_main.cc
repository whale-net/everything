// Sensorboard main loop — dynamic config variant.
//
// Reset lifecycle:
//   - Power cycle / normal boot: load NVS config → apply → connect.
//   - MQTT config push: queued in callback, applied from loop() (I2C-safe).
//   - MQTT "reset" command: soft restart, config preserved.
//   - MQTT "ota_check" command: check for a firmware offer now.
//   - MQTT "rotate_credential" command: replace the device credential.
//   - MQTT "factory_reset" command: clear NVS config → restart (blank slate).
//   - Every 3-4 minutes: the same check, in case the command was missed.
//   - BOOT button: released within 5 s restarts; held 5 s enters provisioning.
//   - No stored Wi-Fi network at boot: enters provisioning.
//
// No sensors are compiled in — all sensor instances are factory-created by
// ConfigApplier from the DeviceConfig pushed over MQTT.

#include <Arduino.h>
#include <esp_system.h>
#include <esp_timer.h>

#include <atomic>

#include "board_pins.h"
#include "firmware/proto/config.pb.h"
#include "firmware/button/button_gesture.h"
#include "firmware/config/config_applier.h"
#include "firmware/config/config_store.h"
#include "firmware/credentials/attempt_monitor.h"
#include "firmware/credentials/broker_config.h"
#include "firmware/credentials/redact.h"
#include "firmware/i2c/i2c_bus.h"
#include "firmware/led/led_pattern.h"
#include "firmware/mode/mode_controller.h"
#include "firmware/credentials/device_session.h"
#include "firmware/mqtt/firmware_publisher.h"
#include "firmware/mqtt/nvs_update_state.h"
#include "firmware/network/esp32_platform.h"
#include "firmware/network/network_manager.h"
#include "firmware/network/tls_gate.h"
#include "firmware/ota/esp32_ota.h"
#include "firmware/portal/esp32_hotspot.h"
#include "firmware/portal/portal_page.h"
#include "firmware/portal/portal_provisioning.h"
#include "firmware/portal/sticker_password.h"
#include "firmware/sensor/sensor.h"
#include "pw_log/log.h"
#include "pw_span/span.h"

// Provided by //firmware/network:esp32_platform
bool WiFiIsConnected();

// Provided by elegoo_dynamic_config.cc
firmware::II2CBus& GetBus();
pw::span<firmware::ISensor* const> GetSensors();
firmware::NetworkManager& GetNetwork();
firmware::FirmwarePublisher& GetPublisher();
firmware::ConfigStore& GetConfigStore();
firmware::ConfigApplier& GetConfigApplier();
firmware::DeviceSession* GetDeviceSession();
bool HasStoredWifi();
const char* GetDeviceIdString();
firmware::ISettingsStore& GetSettingsStore();
firmware::IAttemptLog& GetAttemptLog();
firmware::BrokerEndpoint ResolveMqttBroker(
    const firmware::deviceapi::TokenResponse* token);


static void CheckSensorNames(pw::span<firmware::ISensor* const> sensors) {
    for (size_t i = 0; i < sensors.size(); ++i) {
        for (size_t j = i + 1; j < sensors.size(); ++j) {
            if (strcmp(sensors[i]->name(), sensors[j]->name()) == 0) {
                while (true) {
                    PW_LOG_ERROR(
                        "DUPLICATE SENSOR NAME '%s' at indices %u and %u — "
                        "fix the config and reflash",
                        sensors[i]->name(),
                        static_cast<unsigned>(i),
                        static_cast<unsigned>(j));
                    delay(5000);
                }
            }
        }
    }
}

static void DoReset(firmware::FirmwarePublisher::PendingReset reset) {
    GetPublisher().PublishOffline();
    delay(200);
    if (reset == firmware::FirmwarePublisher::PendingReset::kFactory) {
        PW_LOG_INFO("Factory reset: clearing NVS config");
        GetConfigStore().Clear();
        delay(100);
    }
    PW_LOG_INFO("Restarting...");
    delay(100);
    esp_restart();
}

static firmware::ota::Esp32Ota g_ota(FIRMWARE_HARDWARE_TARGET,
                                    FIRMWARE_BUILD_NUMBER);

namespace {

// SSID and password are filled in by setup() before g_mode can start them. The
// password is a secret: never log or publish it.
char g_hotspot_ssid[33] = {};
char g_hotspot_password[firmware::kMaxHotspotPasswordLen + 1] = {};
// The SSID doubles as the device ID shown on the page.
firmware::PortalContent g_portal(GetSettingsStore(), GetAttemptLog(),
                                 g_hotspot_ssid, FIRMWARE_BUILD_NUMBER);
firmware::Esp32Hotspot g_hotspot(g_portal);
firmware::PortalProvisioning g_provisioning(g_hotspot, g_hotspot_ssid,
                                            g_hotspot_password);
firmware::ModeController g_mode(g_provisioning);
bool g_dev_ota = false;

// Shared with the esp_timer task.
std::atomic<firmware::ButtonGesture> g_gesture{firmware::ButtonGesture::kNone};
std::atomic<firmware::LedPattern> g_led{firmware::LedPattern::kNormal};

// Runs on a timer so presses are timed, and the LED blinks, while loop() is
// blocked in a network call.
void TickButtonAndLed(void*) {
    static firmware::ButtonGestureDetector button;
    uint32_t now = millis();
    auto gesture = button.Update(now, digitalRead(board::kButton) == LOW);
    if (gesture != firmware::ButtonGesture::kNone) g_gesture = gesture;
    // Confirm a long hold even if loop() has not picked it up yet.
    auto pattern = g_gesture.load() == firmware::ButtonGesture::kLongPress
                       ? firmware::LedPattern::kProvisioning
                       : g_led.load();
    digitalWrite(board::kLed, firmware::LedLit(pattern, now) ? HIGH : LOW);
}

void StartButtonAndLed() {
    pinMode(board::kButton, INPUT_PULLUP);
    pinMode(board::kLed, OUTPUT);
    esp_timer_create_args_t args = {};
    args.callback = &TickButtonAndLed;
    args.name = "button_led";
    esp_timer_handle_t timer = nullptr;
    if (esp_timer_create(&args, &timer) != ESP_OK ||
        esp_timer_start_periodic(timer, 10 * 1000) != ESP_OK) {
        PW_LOG_ERROR("Button and LED timer failed to start");
    }
}

}  // namespace

void setup() {
    Serial.begin(115200);
    g_ota.OnBoot(millis());
    g_dev_ota = firmware::NvsUpdateState().Load().dev_ota;
    g_led = g_mode.led_pattern(g_dev_ota);
    StartButtonAndLed();

    // Bus must be up before Apply() — it calls sensor->Init() which does I2C.
    if (!GetBus().Init(board::kSda, board::kScl).ok()) {
        PW_LOG_ERROR("I2C bus init failed");
    }

    // Load persisted config and instantiate sensors from chip_type entries.
    // On a fresh device with no NVS config, sensor list stays empty until
    // the first DeviceConfig is pushed over MQTT.
    {
        firmware_DeviceConfig stored = firmware_DeviceConfig_init_zero;
        if (GetConfigStore().Load(&stored).ok()) {
            GetConfigApplier().Apply(stored);
            GetPublisher().SetAppliedConfig(stored);
            PW_LOG_INFO("Dynamic config v%" PRIu64 " loaded: %zu sensors",
                        stored.version, GetSensors().size());
        } else {
            PW_LOG_INFO("No persisted config — waiting for DeviceConfig push");
        }
    }

    CheckSensorNames(GetSensors());

    for (firmware::ISensor* s : GetSensors()) {
        PW_LOG_INFO("Sensor ready: %s @ 0x%02x", s->name(), s->address());
    }

    // Enrol first: the broker login comes from the device-api token.
    if (GetDeviceSession() == nullptr) GetNetwork().Connect();

    snprintf(g_hotspot_ssid, sizeof(g_hotspot_ssid), "%s", GetDeviceIdString());
    if (firmware::LoadStickerPassword(g_hotspot_password,
                                      sizeof(g_hotspot_password))) {
        firmware::GlobalRedactor().Add(g_hotspot_password);
    }
    // Sets the radio to station mode on first use, which would take down a
    // hotspot that was already up.
    GetNetwork();

    g_mode.Boot(millis(), HasStoredWifi());
    g_led = g_mode.led_pattern(g_dev_ota);
}

#ifndef SENSOR_POLL_INTERVAL_MS
#define SENSOR_POLL_INTERVAL_MS 60000
#endif

void loop() {
    static uint32_t seen_connects = 0;
    static uint32_t last_publish_ms = 0;

    // First, so a press is acted on before the next blocking call.
    if (g_mode.Update(millis(),
                      g_gesture.exchange(firmware::ButtonGesture::kNone))) {
        DoReset(firmware::FirmwarePublisher::PendingReset::kSoft);
    }
    g_led = g_mode.led_pattern(g_dev_ota);
    if (g_portal.restart_needed()) {
        delay(1000);  // let the "saved" page reach the phone
        DoReset(firmware::FirmwarePublisher::PendingReset::kSoft);
    }

    if (auto* session = GetDeviceSession()) {
        if (GetPublisher().TakeOtaCheck()) session->RequestOfferCheck();
        if (GetPublisher().TakeRotateCredential()) {
            // A rollback could land on firmware that cannot finish a rotation.
            if (g_ota.pending_verify()) {
                PW_LOG_WARN("rotate_credential ignored until the new image is confirmed");
            } else {
                session->RequestRotation();
            }
        }
        bool fresh = session->Poll(millis(), PlatformEpochSec());
        if (fresh) {
            const auto& t = session->token();
            // First login connects; a renewal drops the old session and
            // reconnects at once with the new one.
            bool renewal = GetNetwork().state() ==
                           firmware::NetworkManager::State::kReady;
            if (renewal) MQTTDisconnect();
            firmware::BrokerEndpoint broker = ResolveMqttBroker(&t);
            GetNetwork().UpdateMqttBroker(broker.host, broker.port, broker.tls);
            GetNetwork().UpdateMqttLogin(t.username, t.password, t.client_id);
            GetNetwork().Connect();
            g_ota.NoteTokenObtained();
            // A pending new image must settle before it may install another.
            g_ota.HandleOffer(session->offer_json(), /*unprompted=*/false);
        }
        auto check = session->TakeCheck();
        if (check != firmware::DeviceSession::Check::kNone &&
            g_ota.HandleOffer(
                session->offer_json(),
                check == firmware::DeviceSession::Check::kPeriodic)) {
            GetPublisher().PublishFirmwareReport();
        }
    }
    if (PlatformEpochSec() >= firmware::network::kMinValidEpochSec) g_ota.NoteClockSet();

    auto state = GetNetwork().Poll();
    MQTTLoop();
    if (state == firmware::NetworkManager::State::kReady) g_ota.NoteBrokerConnected();
    g_ota.Tick(millis());
    static firmware::ConnectionMonitor monitor(GetAttemptLog());
    monitor.Update(millis(), WiFiIsConnected(), GetNetwork().connect_count(),
                   state == firmware::NetworkManager::State::kBackoff);

    // A token renewal reconnects within one Poll(), so count sessions rather
    // than watch for a state change.
    if (state == firmware::NetworkManager::State::kReady &&
        GetNetwork().connect_count() != seen_connects) {
        seen_connects = GetNetwork().connect_count();
        GetPublisher().OnConnect();
    }

    // Apply queued config and handle reset requests. Safe to do I2C here.
    auto reset = GetPublisher().ProcessPending();
    if (reset != firmware::FirmwarePublisher::PendingReset::kNone) {
        DoReset(reset);
        return;  // unreachable, but keeps the compiler happy
    }

    // TODO: use ConfigApplier::PollIntervalMs() for per-sensor scheduling.
    uint32_t now = millis();
    if (state == firmware::NetworkManager::State::kReady &&
        (now - last_publish_ms) >= SENSOR_POLL_INTERVAL_MS) {
        GetPublisher().PublishReadings();
        last_publish_ms = now;
    }

    delay(100);
}
