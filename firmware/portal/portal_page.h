#pragma once

// The provisioning page: board state and the settings form. Stored secrets are
// only ever represented as set / not set.

#include <cstdint>
#include <string>

#include "firmware/credentials/attempt_result.h"
#include "firmware/portal/portal_settings.h"

namespace firmware {

// Deliberately has no member that can hold a secret.
struct PortalState {
  std::string device_id;
  uint32_t build = 0;
  bool dev_ota = false;
  std::string wifi_ssid;
  std::string api_host;  // "" = built-in default
  bool wifi_pass_set = false;
  bool enrol_code_set = false;
  bool credential_set = false;
  AttemptResult enrolment = AttemptResult::kNone;
  AttemptResult connection = AttemptResult::kNone;
};

PortalState ReadPortalState(ISettingsStore& store, IAttemptLog& attempts,
                            const char* device_id, uint32_t build);

// notice, if given, is shown above the board state.
std::string RenderPortalPage(const PortalState& state,
                             const char* notice = nullptr);

// Submitted form arguments.
class IFormFields {
 public:
  virtual ~IFormFields() = default;
  // False if the argument was not submitted.
  virtual bool Get(const char* name, std::string* out) const = 0;
};

// An argument that was not submitted means leave. False if malformed.
bool ParseSettingsForm(const IFormFields& form, SettingsUpdate* out);

// What the hotspot's HTTP server serves.
class PortalContent {
 public:
  // All references and device_id must outlive this object.
  PortalContent(ISettingsStore& store, IAttemptLog& attempts,
                const char* device_id, uint32_t build)
      : store_(store),
        attempts_(attempts),
        device_id_(device_id),
        build_(build) {}

  std::string Page();
  // Applies a submitted form and returns the page to show.
  std::string Submit(const IFormFields& form);
  // Settings are read at boot, so a change takes effect after a restart.
  bool restart_needed() const { return restart_needed_; }

 private:
  std::string Render(const char* notice);

  ISettingsStore& store_;
  IAttemptLog& attempts_;
  const char* device_id_;
  uint32_t build_;
  bool restart_needed_ = false;
};

}  // namespace firmware
