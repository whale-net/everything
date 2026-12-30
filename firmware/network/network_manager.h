#pragma once

// Non-blocking Wi-Fi + MQTT network state machine.
//
// State diagram:
//
//   ┌────────────────────────────────────────────────────────────┐
//   │                                                            │
//   ▼                                                            │
//  kIdle ──connect()──► kConnecting ──WiFi OK──► kReady ──lost──► kBackoff
//                             │                                      │
//                             └──────────── timeout ─────────────────┘
//                                                │
//                                     exponential delay expires
//                                                │
//                                            kConnecting
//
// Key design constraints:
//   - Poll() must return in < 1 ms (never blocks).
//   - No delay(), no busy-wait.
//   - Exponential backoff: 1 s → 2 s → 4 s → … capped at kMaxBackoffSeconds.
//   - WDT is fed externally by the caller between Poll() calls.
//
// Usage:
//   NetworkManager net(ssid, password, mqtt_host, mqtt_port, device_id);
//   net.Connect();
//
//   void loop() {
//     net.Poll();                        // drive the state machine
//     if (net.state() == NetworkManager::State::kReady) {
//       mqtt_client.loop();              // keep-alive, non-blocking
//       if (sensor_timer.IsReady()) {
//         net.Publish(topic, payload);
//         sensor_timer.Reset();
//       }
//     }
//     esp_task_wdt_reset();
//   }

#include <cstdint>

#include "pw_log/log.h"
#include "pw_status/status.h"

namespace firmware {

class NetworkManager {
 public:
  enum class State : uint8_t {
    kIdle,        // No connection attempt in progress.
    kConnecting,  // Wi-Fi association + DHCP + MQTT connect in progress.
    kReady,       // Wi-Fi and MQTT are both up; safe to publish.
    kBackoff,     // Connection failed; waiting before retry.
  };

  static constexpr uint32_t kMaxBackoffSeconds = 64;

  struct Config {
    const char* ssid;
    const char* password;
    const char* mqtt_host;           // nullptr or "" = WiFi only, no MQTT
    uint16_t    mqtt_port;
    const char* device_id;           // MQTT client ID (e.g. eFuse MAC string)
    const char* mqtt_user;           // nullptr = no auth
    const char* mqtt_pass;           // nullptr = no auth
    const char* lwt_topic    = nullptr;    // Last-will topic; nullptr = no LWT
    const char* lwt_payload  = "offline";  // Last-will payload
    bool        mqtt_tls     = false;      // true = TLS (WiFiClientSecure)
    uint32_t connect_timeout_ms = 15'000;  // override in tests for fast timeout
  };

  explicit NetworkManager(const Config& config)
      : config_(config),
        mqtt_enabled_(config.mqtt_host != nullptr &&
                      config.mqtt_host[0] != '\0') {}

  // Override the device_id after construction.  Call before Connect() so the
  // kConnecting handler uses the updated value.
  void set_device_id(const char* id) { config_.device_id = id; }

  // Swap the broker login (e.g. a renewed JWT). When kReady, restarts the MQTT
  // connect immediately with no backoff; the caller drops the old session first.
  void UpdateMqttLogin(const char* user, const char* pass,
                       const char* client_id);

  // Swap the broker endpoint (e.g. the one returned by /v1/token). Copies host
  // into stable storage and recomputes whether MQTT is enabled.
  void UpdateMqttBroker(const char* host, uint16_t port, bool tls);

  // Initiate a connection attempt.  No-op if already kConnecting or kReady.
  void Connect();

  // Drive the state machine.  Must be called every loop() iteration.
  // Returns current state after processing.
  State Poll();

  // Publish a string payload.  Returns OK only when kReady.
  pw::Status Publish(const char* topic, const char* payload);

  // Publish a binary payload (e.g. serialised protobuf).
  // retained=true sets the MQTT retain flag.
  pw::Status Publish(const char* topic, const uint8_t* data, size_t len,
                     bool retained = false);

  // Callback type for incoming MQTT messages.
  using MessageCallback = void(*)(const char* topic,
                                  const uint8_t* payload,
                                  size_t length);

  // Register a callback for incoming MQTT messages.
  // May be called before or after Connect(); set before any incoming messages
  // are expected. Passing nullptr clears the callback. One active callback at a time.
  void SetMessageCallback(MessageCallback cb);

  // Subscribe to an MQTT topic. Returns Unavailable() if not kReady.
  // FirmwarePublisher calls this from OnConnect() on every kReady transition,
  // so NetworkManager does not need to remember subscriptions across reconnects.
  pw::Status Subscribe(const char* topic);

  State state() const { return state_; }

  // Username of the current broker login ("" when unauthenticated).
  const char* mqtt_user() const {
    return config_.mqtt_user != nullptr ? config_.mqtt_user : "";
  }

  // Number of broker sessions established. A change means subscriptions are
  // gone, even if the reconnect finished within one Poll().
  uint32_t connect_count() const { return connect_count_; }

  // Milliseconds spent in the current state (for diagnostics).
  uint32_t state_age_ms() const;

 private:
  void TransitionTo(State next);
  void PollConnecting();
  void PollReady();
  void PollBackoff();

  uint32_t NextBackoffMs() const;

  Config config_;
  char mqtt_host_storage_[64] = {};
  bool mqtt_enabled_;
  MessageCallback message_callback_ = nullptr;
  State state_ = State::kIdle;
  uint32_t state_entered_ms_ = 0;  // PlatformNowMs() when state last changed.
  uint32_t backoff_attempt_ = 0;   // Increments on each consecutive failure.
  uint32_t connect_count_ = 0;
};

// Returns human-readable state name for logging.
const char* StateToString(NetworkManager::State state);

}  // namespace firmware
