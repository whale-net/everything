#include "firmware/portal/esp32_portal_store.h"

#include <Preferences.h>

namespace firmware {
namespace {

constexpr char kStatusNs[] = "status";

const char* AttemptKey(Attempt attempt) {
  return attempt == Attempt::kEnrolment ? "enrol" : "conn";
}

}  // namespace

bool Esp32PortalStore::Get(const char* ns, const char* key, std::string* out) {
  Preferences p;
  if (!p.begin(ns, /*readOnly=*/true)) return false;
  String v = p.isKey(key) ? p.getString(key, "") : String();
  p.end();
  out->assign(v.c_str(), v.length());
  return v.length() > 0;
}

bool Esp32PortalStore::Put(const char* ns, const char* key, const char* value) {
  Preferences p;
  if (!p.begin(ns, /*readOnly=*/false)) return false;
  bool ok = p.putString(key, value) > 0;
  p.end();
  return ok;
}

bool Esp32PortalStore::Remove(const char* ns, const char* key) {
  Preferences p;
  if (!p.begin(ns, /*readOnly=*/false)) return false;
  bool ok = !p.isKey(key) || p.remove(key);
  p.end();
  return ok;
}

void Esp32PortalStore::Record(Attempt attempt, AttemptResult result) {
  if (Last(attempt) == result) return;  // spare the flash
  Preferences p;
  if (!p.begin(kStatusNs, /*readOnly=*/false)) return;
  p.putUChar(AttemptKey(attempt), static_cast<uint8_t>(result));
  p.end();
}

AttemptResult Esp32PortalStore::Last(Attempt attempt) {
  Preferences p;
  if (!p.begin(kStatusNs, /*readOnly=*/true)) return AttemptResult::kNone;
  const char* key = AttemptKey(attempt);
  uint8_t v = p.isKey(key) ? p.getUChar(key, 0) : 0;
  p.end();
  if (v > static_cast<uint8_t>(AttemptResult::kBrokerFailed)) {
    return AttemptResult::kNone;
  }
  return static_cast<AttemptResult>(v);
}

}  // namespace firmware
