#pragma once

// In-memory ISettingsStore and IAttemptLog for the portal tests.

#include <map>
#include <string>
#include <utility>
#include <vector>

#include "firmware/credentials/attempt_result.h"
#include "firmware/portal/portal_settings.h"

namespace firmware {

class PortalFakeStore final : public ISettingsStore {
 public:
    using Key = std::pair<std::string, std::string>;  // namespace, key

    bool Get(const char* ns, const char* key, std::string* out) override {
        auto it = data.find({ns, key});
        if (it == data.end() || it->second.empty()) return false;
        *out = it->second;
        return true;
    }
    bool Put(const char* ns, const char* key, const char* value) override {
        writes.push_back({ns, key});
        if (fail_writes) return false;
        data[{ns, key}] = value;
        return true;
    }
    bool Remove(const char* ns, const char* key) override {
        writes.push_back({ns, key});
        if (fail_writes) return false;
        data.erase({ns, key});
        return true;
    }

    std::map<Key, std::string> data;
    std::vector<Key> writes;  // every Put and Remove attempted
    bool fail_writes = false;
};

class PortalFakeAttemptLog final : public IAttemptLog {
 public:
    void Record(Attempt attempt, AttemptResult result) override {
        results[attempt] = result;
    }
    AttemptResult Last(Attempt attempt) override { return results[attempt]; }

    std::map<Attempt, AttemptResult> results;
};

// A provisioned, enrolled board with pushed sensor config and USB-only keys.
inline std::map<PortalFakeStore::Key, std::string> PortalProvisionedData() {
    return {
        {{"creds", "wifi_ssid"}, "HomeNet"},
        {{"creds", "wifi_pass"}, "SECRETwifi01"},
        {{"creds", "api_host"}, "api.example.test"},
        {{"creds", "enrol_code"}, "SECRETcode02"},
        {{"creds", "mqtt_host"}, "10.0.0.2"},
        {{"creds", "mqtt_pass"}, "SECRETmqtt03"},
        {{"update", "dev_ota"}, "0"},
        {{"update", "last_result"}, "2"},
        {{"identity", "credential"}, "SECRETcred04"},
        {{"identity", "pending_cred"}, "SECRETpend05"},
        {{"identity", "ar_mark"}, "17"},
        {{"config", "device_cfg"}, "sensor-config-blob"},
    };
}

}  // namespace firmware
