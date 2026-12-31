#include "firmware/portal/portal_settings.h"

#include <cstring>

namespace firmware {
namespace {

// Printable ASCII with no space, quote or backslash, so the value can go into
// a JSON body or an HTTP header untouched.
bool IsPlainToken(const std::string& v) {
  for (char c : v) {
    if (c <= ' ' || c > '~' || c == '"' || c == '\\') return false;
  }
  return true;
}

bool IsHostName(const std::string& v) {
  for (char c : v) {
    bool ok = (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
              (c >= '0' && c <= '9') || c == '.' || c == '-';
    if (!ok) return false;
  }
  return true;
}

// Limits match what the firmware can read back and use.
bool IsValidValue(Setting setting, const std::string& v) {
  if (v.empty() || v.find('\0') != std::string::npos) return false;
  switch (setting) {
    case Setting::kWifiSsid:
      return v.size() <= 32;
    case Setting::kWifiPass:
      return v.size() >= 8 && v.size() <= 63;
    case Setting::kApiHost:
      return v.size() <= 95 && IsHostName(v);
    case Setting::kEnrolCode:
      return v.size() <= 32 && IsPlainToken(v);
    case Setting::kDevOta:
      return v == "0" || v == "1";
  }
  return false;
}

}  // namespace

ApplyStatus ApplySettings(const SettingsUpdate& update, ISettingsStore& store) {
  bool any = false;
  for (size_t i = 0; i < kSettingCount; ++i) {
    const FieldChange& f = update.fields[i];
    if (f.action == FieldAction::kLeave) continue;
    any = true;
    if (f.action == FieldAction::kSet &&
        !IsValidValue(static_cast<Setting>(i), f.value)) {
      return ApplyStatus::kInvalid;
    }
  }
  if (!any) return ApplyStatus::kNothingToDo;

  for (size_t i = 0; i < kSettingCount; ++i) {
    const FieldChange& f = update.fields[i];
    const SettingLocation& at = kSettingLocations[i];
    if (f.action == FieldAction::kSet) {
      if (!store.Put(at.ns, at.key, f.value.c_str())) {
        return ApplyStatus::kStoreFailed;
      }
    } else if (f.action == FieldAction::kClear) {
      if (!store.Remove(at.ns, at.key)) return ApplyStatus::kStoreFailed;
    }
  }
  return ApplyStatus::kApplied;
}

}  // namespace firmware
