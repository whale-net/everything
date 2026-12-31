#include "firmware/portal/portal_page.h"

namespace firmware {
namespace {

std::string Escape(const std::string& in) {
  std::string out;
  out.reserve(in.size());
  for (char c : in) {
    switch (c) {
      case '&': out += "&amp;"; break;
      case '<': out += "&lt;"; break;
      case '>': out += "&gt;"; break;
      case '"': out += "&quot;"; break;
      case '\'': out += "&#39;"; break;
      default: out += c;
    }
  }
  return out;
}

const char* Describe(AttemptResult result) {
  switch (result) {
    case AttemptResult::kNone: return "none recorded";
    case AttemptResult::kOk: return "succeeded";
    case AttemptResult::kNoNetwork: return "failed: no network";
    case AttemptResult::kServerUnreachable:
      return "failed: server unreachable";
    case AttemptResult::kCodeRefused:
      return "failed: code refused (wrong or expired)";
    case AttemptResult::kCredentialRefused:
      return "failed: credential refused";
    case AttemptResult::kServerError: return "failed: server error";
    case AttemptResult::kBrokerFailed: return "failed: broker connection";
  }
  return "unknown";
}

// Never pre-filled with a stored or submitted value.
struct FieldSpec {
  const char* name;
  const char* label;
  const char* type;
  const char* hint;
};

constexpr FieldSpec kTextFields[] = {
    {"wifi_ssid", "Wi-Fi network", "text", "Up to 32 characters."},
    {"wifi_pass", "Wi-Fi password", "password",
     "8 to 63 characters. Clear it for an open network."},
    {"api_host", "Server address", "text",
     "Host name only. Clear it to use the built-in default."},
    {"enrol_code", "Enrolment code", "password", "Up to 32 characters."},
};

void AppendActionSelect(std::string& html, const char* name) {
  html += "<select name=";
  html += name;
  html +=
      "_action><option value=leave>Leave unchanged</option>"
      "<option value=set>Set</option>"
      "<option value=clear>Clear</option></select>";
}

void AppendRow(std::string& html, const char* label, const std::string& value) {
  html += "<dt>";
  html += label;
  html += "</dt><dd>";
  html += value;
  html += "</dd>";
}

const char* SetOrNot(bool set) { return set ? "set" : "not set"; }

// False if the value given for a field is not one the user asked to apply.
bool ParseField(const IFormFields& form, const char* name, FieldChange* out) {
  std::string action;
  std::string value;
  form.Get((std::string(name) + "_action").c_str(), &action);
  bool has_value = form.Get(name, &value);
  if (action.empty() || action == "leave") {
    // A typed value with no "Set" would otherwise be dropped silently.
    return value.empty();
  }
  if (action == "clear") {
    out->action = FieldAction::kClear;
    return true;
  }
  if (action != "set" || !has_value) return false;
  out->action = FieldAction::kSet;
  out->value = value;
  return true;
}

// Phone keyboards like to add a space after a word.
void TrimSpaces(std::string& v) {
  size_t first = v.find_first_not_of(' ');
  if (first == std::string::npos) {
    v.clear();
    return;
  }
  v = v.substr(first, v.find_last_not_of(' ') - first + 1);
}

}  // namespace

PortalState ReadPortalState(ISettingsStore& store, IAttemptLog& attempts,
                            const char* device_id, uint32_t build) {
  PortalState state;
  state.device_id = device_id;
  state.build = build;

  auto read = [&store](Setting s, std::string* out) {
    const SettingLocation& at = kSettingLocations[static_cast<size_t>(s)];
    if (!store.Get(at.ns, at.key, out)) out->clear();
  };
  auto is_set = [&store](const char* ns, const char* key) {
    std::string secret;
    bool set = store.Get(ns, key, &secret);
    secret.assign(secret.size(), '\0');
    return set;
  };

  std::string dev_ota;
  read(Setting::kDevOta, &dev_ota);
  state.dev_ota = dev_ota == "1";
  read(Setting::kWifiSsid, &state.wifi_ssid);
  read(Setting::kApiHost, &state.api_host);
  state.wifi_pass_set = is_set("creds", "wifi_pass");
  state.enrol_code_set = is_set("creds", "enrol_code");
  state.credential_set = is_set("identity", "credential");
  state.enrolment = attempts.Last(Attempt::kEnrolment);
  state.connection = attempts.Last(Attempt::kConnection);
  return state;
}

std::string RenderPortalPage(const PortalState& state, const char* notice) {
  std::string html =
      "<!doctype html><meta charset=utf-8>"
      "<meta name=viewport content='width=device-width'>"
      "<title>Sensor board setup</title><h1>Sensor board setup</h1>";
  if (notice != nullptr) {
    html += "<p><strong>" + Escape(notice) + "</strong></p>";
  }

  html += "<dl>";
  AppendRow(html, "Device ID", Escape(state.device_id));
  AppendRow(html, "Running build", std::to_string(state.build));
  AppendRow(html, "Dev-update mode", state.dev_ota ? "on" : "off");
  AppendRow(html, "Wi-Fi network",
            state.wifi_ssid.empty() ? "not set" : Escape(state.wifi_ssid));
  AppendRow(html, "Wi-Fi password", SetOrNot(state.wifi_pass_set));
  AppendRow(html, "Server address",
            state.api_host.empty() ? "built-in default"
                                   : Escape(state.api_host));
  AppendRow(html, "Enrolment code", SetOrNot(state.enrol_code_set));
  AppendRow(html, "Device credential", SetOrNot(state.credential_set));
  AppendRow(html, "Last enrolment", Describe(state.enrolment));
  AppendRow(html, "Last connection", Describe(state.connection));
  html += "</dl><form method=post action=/save autocomplete=off>";

  for (const FieldSpec& f : kTextFields) {
    html += "<fieldset><legend>";
    html += f.label;
    html += "</legend>";
    AppendActionSelect(html, f.name);
    html += " <input name=";
    html += f.name;
    html += " type=";
    html += f.type;
    html +=
        " autocomplete=new-password autocapitalize=off autocorrect=off><br>"
        "<small>";
    html += f.hint;
    html += "</small></fieldset>";
  }
  html += "<fieldset><legend>Dev-update mode (operator only)</legend>";
  AppendActionSelect(html, "dev_ota");
  html +=
      " <select name=dev_ota><option value=''>-</option>"
      "<option value=1>on</option><option value=0>off</option></select>"
      "</fieldset><p><button>Save</button></p></form>";
  return html;
}

bool ParseSettingsForm(const IFormFields& form, SettingsUpdate* out) {
  SettingsUpdate update;
  for (size_t i = 0; i < kSettingCount; ++i) {
    // Form arguments are named after the stored keys.
    if (!ParseField(form, kSettingLocations[i].key, &update.fields[i])) {
      return false;
    }
  }
  TrimSpaces(update[Setting::kApiHost].value);
  TrimSpaces(update[Setting::kEnrolCode].value);
  *out = update;
  return true;
}

std::string PortalContent::Page() { return Render(nullptr); }

std::string PortalContent::Submit(const IFormFields& form) {
  SettingsUpdate update;
  if (!ParseSettingsForm(form, &update)) {
    return Render(
        "Nothing was saved. Choose Set for each value you type, or leave the "
        "box empty.");
  }
  switch (ApplySettings(update, store_)) {
    case ApplyStatus::kApplied:
      restart_needed_ = true;
      return Render("Saved. The board is restarting to use the new settings.");
    case ApplyStatus::kNothingToDo:
      return Render("Nothing to change.");
    case ApplyStatus::kInvalid:
      return Render("Nothing was saved. Check the limits under each field.");
    case ApplyStatus::kStoreFailed:
      break;
  }
  return Render("Some settings could not be saved. Please try again.");
}

std::string PortalContent::Render(const char* notice) {
  return RenderPortalPage(
      ReadPortalState(store_, attempts_, device_id_, build_), notice);
}

}  // namespace firmware
