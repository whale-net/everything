#include "firmware/portal/esp32_portal_store.h"

namespace firmware {

bool Esp32PortalStore::Get(const char*, const char*, std::string*) {
  return false;
}
bool Esp32PortalStore::Put(const char*, const char*, const char*) {
  return false;
}
bool Esp32PortalStore::Remove(const char*, const char*) { return false; }
void Esp32PortalStore::Record(Attempt, AttemptResult) {}
AttemptResult Esp32PortalStore::Last(Attempt) { return AttemptResult::kNone; }

}  // namespace firmware
