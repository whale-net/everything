#include "firmware/portal/portal_settings.h"

#include <string>

#include "firmware/portal/portal_fake_store.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

SettingsUpdate Change(Setting s, FieldAction action, const std::string& value) {
    SettingsUpdate u;
    u[s] = {action, value};
    return u;
}

const char* PortalValidValue(Setting s) {
    switch (s) {
        case Setting::kWifiSsid: return "NewNet";
        case Setting::kWifiPass: return "newpassword";
        case Setting::kApiHost: return "other.example.test";
        case Setting::kEnrolCode: return "NEWCODE";
        case Setting::kDevOta: return "1";
    }
    return "";
}

TEST(PortalSettings, SettingOneKeyLeavesEveryOtherStoredValue) {
    for (size_t i = 0; i < kSettingCount; ++i) {
        const Setting s = static_cast<Setting>(i);
        PortalFakeStore store;
        store.data = PortalProvisionedData();
        auto expected = store.data;
        expected[{kSettingLocations[i].ns, kSettingLocations[i].key}] =
            PortalValidValue(s);

        EXPECT_TRUE(ApplySettings(Change(s, FieldAction::kSet,
                                         PortalValidValue(s)),
                                  store) == ApplyStatus::kApplied);
        EXPECT_TRUE(store.data == expected);
        EXPECT_EQ(store.writes.size(), 1u);
    }
}

TEST(PortalSettings, ClearingOneKeyRemovesOnlyThatKey) {
    for (size_t i = 0; i < kSettingCount; ++i) {
        PortalFakeStore store;
        store.data = PortalProvisionedData();
        auto expected = store.data;
        expected.erase({kSettingLocations[i].ns, kSettingLocations[i].key});

        EXPECT_TRUE(ApplySettings(Change(static_cast<Setting>(i),
                                         FieldAction::kClear, ""),
                                  store) == ApplyStatus::kApplied);
        EXPECT_TRUE(store.data == expected);
        EXPECT_EQ(store.writes.size(), 1u);
    }
}

TEST(PortalSettings, NothingSubmittedWritesNothing) {
    PortalFakeStore store;
    store.data = PortalProvisionedData();
    EXPECT_TRUE(ApplySettings(SettingsUpdate{}, store) ==
                ApplyStatus::kNothingToDo);
    EXPECT_TRUE(store.writes.empty());
}

TEST(PortalSettings, OneInvalidFieldWritesNothing) {
    const struct {
        Setting setting;
        std::string value;
    } bad[] = {
        {Setting::kWifiSsid, ""},
        {Setting::kWifiSsid, std::string(33, 'a')},
        {Setting::kWifiPass, "short"},
        {Setting::kWifiPass, std::string(64, 'a')},
        {Setting::kApiHost, "http://x.test"},
        {Setting::kApiHost, std::string(96, 'a')},
        {Setting::kEnrolCode, "a\"b"},
        {Setting::kEnrolCode, std::string(33, 'a')},
        {Setting::kDevOta, "yes"},
        {Setting::kWifiSsid, std::string("a\0b", 3)},
    };
    for (const auto& b : bad) {
        PortalFakeStore store;
        store.data = PortalProvisionedData();
        SettingsUpdate u = Change(b.setting, FieldAction::kSet, b.value);
        // A valid change to another key must not be applied either.
        const Setting other = b.setting == Setting::kWifiSsid
                                  ? Setting::kApiHost
                                  : Setting::kWifiSsid;
        u[other] = {FieldAction::kSet, PortalValidValue(other)};
        EXPECT_TRUE(ApplySettings(u, store) == ApplyStatus::kInvalid);
        EXPECT_TRUE(store.writes.empty());
    }
}

TEST(PortalSettings, StoreFailureIsReported) {
    PortalFakeStore store;
    store.fail_writes = true;
    EXPECT_TRUE(ApplySettings(Change(Setting::kWifiSsid, FieldAction::kSet, "a"),
                              store) == ApplyStatus::kStoreFailed);
    EXPECT_TRUE(ApplySettings(Change(Setting::kWifiSsid, FieldAction::kClear, ""),
                              store) == ApplyStatus::kStoreFailed);
}

}  // namespace
}  // namespace firmware
