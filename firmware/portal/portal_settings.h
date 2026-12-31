#pragma once

// Partial settings update from the provisioning page. Uses the namespaces and
// keys of the USB provision tool: only the named keys are set or removed.

#include <cstddef>
#include <cstdint>
#include <string>

namespace firmware {

enum class Setting : uint8_t {
  kWifiSsid,
  kWifiPass,
  kApiHost,
  kEnrolCode,
  kDevOta,  // operator-only; stored "1"/"0"
};
inline constexpr size_t kSettingCount = 5;

struct SettingLocation {
  const char* ns;
  const char* key;
};

// The only keys the portal ever writes.
inline constexpr SettingLocation kSettingLocations[kSettingCount] = {
    {"creds", "wifi_ssid"},  {"creds", "wifi_pass"}, {"creds", "api_host"},
    {"creds", "enrol_code"}, {"update", "dev_ota"},
};

enum class FieldAction : uint8_t { kLeave, kSet, kClear };

struct FieldChange {
  FieldAction action = FieldAction::kLeave;
  std::string value;  // may be a secret: never log or echo
};

struct SettingsUpdate {
  FieldChange fields[kSettingCount];  // indexed by Setting

  FieldChange& operator[](Setting s) {
    return fields[static_cast<size_t>(s)];
  }
  const FieldChange& operator[](Setting s) const {
    return fields[static_cast<size_t>(s)];
  }
};

// String key/value storage by namespace.
class ISettingsStore {
 public:
  virtual ~ISettingsStore() = default;
  // False if the key is absent or empty.
  virtual bool Get(const char* ns, const char* key, std::string* out) = 0;
  virtual bool Put(const char* ns, const char* key, const char* value) = 0;
  // True once the key is absent.
  virtual bool Remove(const char* ns, const char* key) = 0;
};

enum class ApplyStatus : uint8_t {
  kApplied,
  kNothingToDo,
  kInvalid,  // nothing was written
  kStoreFailed,
};

// Validates every changed field before writing any of them.
ApplyStatus ApplySettings(const SettingsUpdate& update, ISettingsStore& store);

}  // namespace firmware
