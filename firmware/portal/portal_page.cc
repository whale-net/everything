#include "firmware/portal/portal_page.h"

namespace firmware {

PortalState ReadPortalState(ISettingsStore&, IAttemptLog&, const char*,
                            uint32_t) {
  return {};
}

std::string RenderPortalPage(const PortalState&) { return {}; }

bool ParseSettingsForm(const IFormFields&, SettingsUpdate*) { return false; }

std::string PortalContent::Page() {
  return RenderPortalPage(
      ReadPortalState(store_, attempts_, device_id_, build_));
}

std::string PortalContent::Submit(const IFormFields&) { return Page(); }

}  // namespace firmware
