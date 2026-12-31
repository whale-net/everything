#pragma once

// Default-NVS settings store and attempt log. ESP32 only.

#include "firmware/credentials/attempt_result.h"
#include "firmware/portal/portal_settings.h"

namespace firmware {

// Attempt results live in namespace "status", keys "enrol" and "conn".
class Esp32PortalStore final : public ISettingsStore, public IAttemptLog {
 public:
  bool Get(const char* ns, const char* key, std::string* out) override;
  bool Put(const char* ns, const char* key, const char* value) override;
  bool Remove(const char* ns, const char* key) override;

  void Record(Attempt attempt, AttemptResult result) override;
  AttemptResult Last(Attempt attempt) override;
};

}  // namespace firmware
