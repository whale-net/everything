#include "firmware/portal/portal_settings.h"

namespace firmware {

ApplyStatus ApplySettings(const SettingsUpdate&, ISettingsStore&) {
  return ApplyStatus::kNothingToDo;
}

}  // namespace firmware
