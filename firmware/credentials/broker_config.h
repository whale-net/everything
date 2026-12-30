#pragma once

// Resolves the board's MQTT broker endpoint from its three sources:
// explicit NVS keys, the /v1/token broker endpoint, and compile-time defaults.

#include <cstdint>

#include "firmware/credentials/firmware_defaults.h"

namespace firmware {

// Presence flags distinguish an explicitly provisioned NVS key from an absent
// one, so a cleared key falls through to the token or the build default.
struct BrokerSources {
  bool nvs_has_host = false;
  const char* nvs_host = "";
  bool nvs_has_port = false;
  uint16_t nvs_port = 0;
  bool nvs_has_tls = false;
  bool nvs_tls = false;

  bool token_has_host = false;
  const char* token_host = "";
  bool token_has_port = false;
  uint16_t token_port = 0;
  bool token_has_tls = false;
  bool token_tls = false;
};

struct BrokerEndpoint {
  const char* host = firmware::defaults::kMqttHost;
  uint16_t port = firmware::defaults::kMqttPort;
  bool tls = firmware::defaults::kMqttTls;
};

// Precedence is per key: explicit NVS > token > compile-time default. A token
// never downgrades TLS to plaintext; only an explicit NVS mqtt_tls=0 can.
inline BrokerEndpoint ResolveBrokerEndpoint(const BrokerSources& s) {
  BrokerEndpoint out;
  if (s.nvs_has_host && s.nvs_host != nullptr && s.nvs_host[0] != '\0') {
    out.host = s.nvs_host;
  } else if (s.token_has_host && s.token_host != nullptr &&
             s.token_host[0] != '\0') {
    out.host = s.token_host;
  }
  if (s.nvs_has_port && s.nvs_port != 0) {
    out.port = s.nvs_port;
  } else if (s.token_has_port && s.token_port != 0) {
    out.port = s.token_port;
  }
  if (s.nvs_has_tls) {
    out.tls = s.nvs_tls;
  } else if (s.token_has_tls && s.token_tls) {
    out.tls = true;
  }
  return out;
}

}  // namespace firmware
