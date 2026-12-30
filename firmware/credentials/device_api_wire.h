#pragma once

// Wire shapes for leaflab-device-api (/v1/enrol, /v1/token,
// /v1/credential/replace). Unknown response
// fields are ignored; `offer` is optional and kept as raw JSON for the OTA client.

#include <cstddef>
#include <cstdint>

namespace firmware::deviceapi {

inline constexpr size_t kMaxJwt = 1536;
inline constexpr size_t kMaxOffer = 1536;

struct TokenResponse {
  char username[48] = {};
  char client_id[48] = {};
  char password[kMaxJwt] = {};  // the JWT
  int64_t expires_at = 0;       // unix seconds
  bool has_offer = false;
  char offer[kMaxOffer] = {};   // raw JSON object, valid when has_offer

  // Optional broker endpoint; absent fields leave the board on its fallback.
  bool has_mqtt_host = false;
  char mqtt_host[64] = {};
  bool has_mqtt_port = false;
  uint16_t mqtt_port = 0;
  bool has_mqtt_tls = false;
  bool mqtt_tls = false;
};

// Each Build* returns the body length, or 0 if it does not fit / input is
// empty or needs JSON escaping (ids, codes and hex keys never do).
size_t BuildEnrolBody(char* out, size_t cap, const char* device_id,
                      const char* code, const char* credential);
size_t BuildTokenBody(char* out, size_t cap, const char* device_id,
                      const char* credential);

size_t BuildReplaceBody(char* out, size_t cap, const char* device_id,
                        const char* credential, const char* new_credential);

// Returns false if the body is malformed or lacks username/password/expires_at.
bool ParseTokenResponse(const char* json, size_t len, TokenResponse* out);

}  // namespace firmware::deviceapi
