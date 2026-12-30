#pragma once

#include <cstdint>

// Compile-time production defaults for the device-api host and MQTT broker.
// A dev/local build overrides these with Bazel --define flags (the BUILD
// target turns them into preprocessor macros). NVS remains the override
// layer on the board; these are the last resort when NVS omits a key.

#ifndef FIRMWARE_DEFAULT_API_HOST
#define FIRMWARE_DEFAULT_API_HOST device.leaflab.whalenet.dev
#endif
#ifndef FIRMWARE_DEFAULT_MQTT_HOST
#define FIRMWARE_DEFAULT_MQTT_HOST rmq.whalenet.dev
#endif
#ifndef FIRMWARE_DEFAULT_MQTT_PORT
#define FIRMWARE_DEFAULT_MQTT_PORT 40006
#endif
#ifndef FIRMWARE_DEFAULT_MQTT_TLS
#define FIRMWARE_DEFAULT_MQTT_TLS 1
#endif

// Host defaults are unquoted tokens so they survive Bazel --define quoting.
#define FIRMWARE_DEFAULTS_STR_(x) #x
#define FIRMWARE_DEFAULTS_STR(x) FIRMWARE_DEFAULTS_STR_(x)

namespace firmware::defaults {

inline constexpr const char* kApiHost =
    FIRMWARE_DEFAULTS_STR(FIRMWARE_DEFAULT_API_HOST);
inline constexpr const char* kMqttHost =
    FIRMWARE_DEFAULTS_STR(FIRMWARE_DEFAULT_MQTT_HOST);
inline constexpr uint16_t kMqttPort = FIRMWARE_DEFAULT_MQTT_PORT;
inline constexpr bool kMqttTls = FIRMWARE_DEFAULT_MQTT_TLS != 0;

}  // namespace firmware::defaults
