#include "firmware/portal/portal_page.h"

#include <map>
#include <string>
#include <vector>

#include "firmware/portal/portal_fake_store.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

class PortalFakeForm final : public IFormFields {
 public:
    std::map<std::string, std::string> args;
    bool Get(const char* name, std::string* out) const override {
        auto it = args.find(name);
        if (it == args.end()) return false;
        *out = it->second;
        return true;
    }
};

bool Has(const std::string& page, const std::string& text) {
    return page.find(text) != std::string::npos;
}

// Every secret in the seeded and submitted data carries this marker.
bool LeaksSecret(const std::string& page) { return Has(page, "SECRET"); }

struct PortalRig {
    PortalRig() { store.data = PortalProvisionedData(); }
    PortalFakeStore store;
    PortalFakeAttemptLog attempts;
    PortalContent content{store, attempts, "leaflab-aabbcc", 42};
};

TEST(PortalPage, StateHoldsSecretsOnlyAsSetFlags) {
    PortalRig rig;
    PortalState s =
        ReadPortalState(rig.store, rig.attempts, "leaflab-aabbcc", 42);
    EXPECT_TRUE(s.wifi_pass_set);
    EXPECT_TRUE(s.enrol_code_set);
    EXPECT_TRUE(s.credential_set);
    EXPECT_FALSE(LeaksSecret(s.device_id + s.wifi_ssid + s.api_host));
    EXPECT_TRUE(rig.store.writes.empty());

    rig.store.data.clear();
    s = ReadPortalState(rig.store, rig.attempts, "leaflab-aabbcc", 42);
    EXPECT_FALSE(s.wifi_pass_set);
    EXPECT_FALSE(s.enrol_code_set);
    EXPECT_FALSE(s.credential_set);
    EXPECT_FALSE(s.dev_ota);
    EXPECT_TRUE(s.wifi_ssid.empty());
}

TEST(PortalPage, ShowsBoardStateAndNoSecret) {
    PortalRig rig;
    rig.store.data[{"update", "dev_ota"}] = "1";
    rig.attempts.results[Attempt::kEnrolment] = AttemptResult::kCodeRefused;
    rig.attempts.results[Attempt::kConnection] = AttemptResult::kNoNetwork;
    const std::string page = rig.content.Page();

    EXPECT_FALSE(LeaksSecret(page));
    EXPECT_TRUE(Has(page, "<dt>Device ID</dt><dd>leaflab-aabbcc</dd>"));
    EXPECT_TRUE(Has(page, "<dt>Running build</dt><dd>42</dd>"));
    EXPECT_TRUE(Has(page, "<dt>Dev-update mode</dt><dd>on</dd>"));
    EXPECT_TRUE(Has(page, "<dt>Wi-Fi password</dt><dd>set</dd>"));
    EXPECT_TRUE(Has(page, "<dt>Enrolment code</dt><dd>set</dd>"));
    EXPECT_TRUE(Has(page, "<dt>Device credential</dt><dd>set</dd>"));
    EXPECT_TRUE(Has(page,
                    "<dt>Last enrolment</dt><dd>failed: code refused (wrong or "
                    "expired)</dd>"));
    EXPECT_TRUE(
        Has(page, "<dt>Last connection</dt><dd>failed: no network</dd>"));
    EXPECT_TRUE(Has(page, "Dev-update mode (operator only)"));
}

TEST(PortalPage, EscapesStoredAndNoticeText) {
    PortalState s;
    s.wifi_ssid = "<a b='\"&'>";
    const std::string page = RenderPortalPage(s, "<i>");
    EXPECT_TRUE(Has(page, "&lt;a b=&#39;&quot;&amp;&#39;&gt;"));
    EXPECT_TRUE(Has(page, "&lt;i&gt;"));
    EXPECT_FALSE(Has(page, "<i>"));
}

TEST(PortalForm, UnsubmittedKeysAreLeft) {
    PortalFakeForm form;
    form.args = {{"wifi_ssid_action", "set"}, {"wifi_ssid", "NewNet"}};
    SettingsUpdate u;
    ASSERT_TRUE(ParseSettingsForm(form, &u));
    for (size_t i = 0; i < kSettingCount; ++i) {
        const bool ssid = static_cast<Setting>(i) == Setting::kWifiSsid;
        EXPECT_TRUE(u.fields[i].action ==
                    (ssid ? FieldAction::kSet : FieldAction::kLeave));
    }
    EXPECT_TRUE(u[Setting::kWifiSsid].value == "NewNet");
}

// The page's own control names drive the parser, with every box left as served.
TEST(PortalForm, UntouchedPageChangesNothing) {
    PortalRig rig;
    const std::string page = rig.content.Page();
    PortalFakeForm form;
    for (const SettingLocation& at : kSettingLocations) {
        const std::string key = at.key;
        EXPECT_TRUE(Has(page, "name=" + key + "_action>"));
        EXPECT_TRUE(Has(page, "name=" + key + " ") ||
                    Has(page, "name=" + key + ">"));
        form.args[key + "_action"] = "leave";
        form.args[key] = "";
    }
    EXPECT_TRUE(Has(rig.content.Submit(form), "Nothing to change."));
    EXPECT_TRUE(rig.store.writes.empty());
    EXPECT_FALSE(rig.content.restart_needed());
}

TEST(PortalForm, TrimsPhoneKeyboardSpacesFromHostAndCodeOnly) {
    PortalFakeForm form;
    form.args = {{"api_host_action", "set"},   {"api_host", " h.test "},
                 {"enrol_code_action", "set"}, {"enrol_code", "CODE "},
                 {"wifi_pass_action", "set"},  {"wifi_pass", " pass word "}};
    SettingsUpdate u;
    ASSERT_TRUE(ParseSettingsForm(form, &u));
    EXPECT_TRUE(u[Setting::kApiHost].value == "h.test");
    EXPECT_TRUE(u[Setting::kEnrolCode].value == "CODE");
    EXPECT_TRUE(u[Setting::kWifiPass].value == " pass word ");
}

TEST(PortalForm, RejectsMalformedSubmissions) {
    const std::map<std::string, std::string> bad[] = {
        {{"wifi_pass", "SECRETtyped"}},  // typed but no action
        {{"wifi_pass_action", "leave"}, {"wifi_pass", "SECRETtyped"}},
        {{"wifi_pass_action", "set"}},  // no value
        {{"wifi_pass_action", "replace"}, {"wifi_pass", "SECRETtyped"}},
    };
    for (const auto& args : bad) {
        PortalRig rig;
        PortalFakeForm form;
        form.args = args;
        form.args["wifi_ssid_action"] = "set";
        form.args["wifi_ssid"] = "NewNet";
        const std::string page = rig.content.Submit(form);
        EXPECT_TRUE(Has(page, "Nothing was saved."));
        EXPECT_FALSE(LeaksSecret(page));
        EXPECT_TRUE(rig.store.writes.empty());
        EXPECT_FALSE(rig.content.restart_needed());
    }
}

TEST(PortalContent, ChangingWifiOnlyKeepsSensorConfigAndIdentity) {
    PortalRig rig;
    auto expected = rig.store.data;
    expected[{"creds", "wifi_ssid"}] = "NewNet";
    expected[{"creds", "wifi_pass"}] = "SECRETnewpass";
    PortalFakeForm form;
    form.args = {{"wifi_ssid_action", "set"},
                 {"wifi_ssid", "NewNet"},
                 {"wifi_pass_action", "set"},
                 {"wifi_pass", "SECRETnewpass"}};

    const std::string page = rig.content.Submit(form);
    EXPECT_TRUE(Has(page, "Saved."));
    EXPECT_FALSE(LeaksSecret(page));
    EXPECT_FALSE(LeaksSecret(rig.content.Page()));
    EXPECT_TRUE(rig.store.data == expected);
    EXPECT_TRUE(rig.content.restart_needed());
}

TEST(PortalContent, NeverEchoesASubmittedSecretWhenSavingFails) {
    PortalFakeForm rejected;
    rejected.args = {{"enrol_code_action", "set"},
                     {"enrol_code", "SECRET has spaces"}};
    PortalRig rig;
    std::string page = rig.content.Submit(rejected);
    EXPECT_TRUE(Has(page, "Check the limits"));
    EXPECT_FALSE(LeaksSecret(page));
    EXPECT_TRUE(rig.store.writes.empty());
    EXPECT_FALSE(rig.content.restart_needed());

    PortalFakeForm form;
    form.args = {{"enrol_code_action", "set"}, {"enrol_code", "SECRETcode09"}};
    rig.store.fail_writes = true;
    page = rig.content.Submit(form);
    EXPECT_TRUE(Has(page, "could not be saved"));
    EXPECT_FALSE(LeaksSecret(page));
    EXPECT_FALSE(rig.content.restart_needed());
}

}  // namespace
}  // namespace firmware
