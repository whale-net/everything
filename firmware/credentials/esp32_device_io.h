#pragma once

// ESP32 implementations of DeviceSession's platform interfaces.

#include "firmware/credentials/device_session.h"

namespace firmware {

// NVS namespace "identity" holds the credential; the enrolment code lives in
// "creds" key "enrol_code" and is erased once enrolled.
class NvsIdentityStore final : public IIdentityStore {
 public:
  bool LoadCredential(char* out, size_t cap) override;
  bool SaveCredential(const char* credential) override;
  bool LoadEnrolCode(char* out, size_t cap) override;
  bool EraseEnrolCode() override;
  bool LoadPendingCredential(char* out, size_t cap) override;
  bool SavePendingCredential(const char* credential) override;
  bool ErasePendingCredential() override;
};

// HTTPS POST to https://<host><path>, verified against the compiled-in roots.
class HttpsDeviceApiClient final : public IHttpClient {
 public:
  explicit HttpsDeviceApiClient(const char* base_host) : host_(base_host) {}
  int PostJson(const char* path, const char* body, char* resp,
               size_t resp_cap) override;

 private:
  const char* host_;
};

class HardwareEntropy final : public IEntropy {
 public:
  void Fill(uint8_t* out, size_t len) override;
};

}  // namespace firmware
