#include "firmware/credentials/device_session.h"

#include <cstring>
#include <string>

#include "firmware/credentials/device_api_wire.h"
#include "firmware/credentials/redact.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

class FakeStore : public IIdentityStore {
 public:
  std::string cred, code, pending;
  bool LoadCredential(char* o, size_t c) override {
    if (cred.empty()) return false;
    snprintf(o, c, "%s", cred.c_str());
    return true;
  }
  bool SaveCredential(const char* v) override { cred = v; return true; }
  bool LoadEnrolCode(char* o, size_t c) override {
    if (code.empty()) return false;
    snprintf(o, c, "%s", code.c_str());
    return true;
  }
  bool EraseEnrolCode() override { code.clear(); return true; }
  bool LoadPendingCredential(char* o, size_t c) override {
    if (pending.empty()) return false;
    snprintf(o, c, "%s", pending.c_str());
    return true;
  }
  bool SavePendingCredential(const char* v) override { pending = v; return true; }
  bool ErasePendingCredential() override { pending.clear(); return true; }
};

class FakeHttp : public IHttpClient {
 public:
  int enrol_status = 200, token_status = 200;
  int enrol_calls = 0, token_calls = 0;
  std::string last_enrol_body;
  std::string token_body =
      "{\"username\":\"dev1\",\"client_id\":\"dev1\",\"password\":\"JWT.JWT.JWT\","
      "\"expires_at\":1800000100,\"future\":{\"a\":[1,2]}}";
  int PostJson(const char* path, const char* body, char* r, size_t cap) override {
    if (strcmp(path, "/v1/enrol") == 0) {
      ++enrol_calls;
      last_enrol_body = body;
      snprintf(r, cap, "{\"board_id\":1}");
      return enrol_status;
    }
    ++token_calls;
    snprintf(r, cap, "%s", token_body.c_str());
    return token_status;
  }
};

class FakeEntropy : public IEntropy {
 public:
  void Fill(uint8_t* o, size_t n) override {
    for (size_t i = 0; i < n; ++i) o[i] = static_cast<uint8_t>(i * 7 + 1);
  }
};

constexpr int64_t kNow = 1800000000;

TEST(DeviceSession, EnrolsWithGeneratedKeyAndErasesCode) {
  FakeStore store; store.code = "ENROLCODE";
  FakeHttp http; FakeEntropy ent;
  DeviceSession s("dev1", &store, &http, &ent);
  EXPECT_EQ(s.Init(), DeviceSession::Phase::kEnrolling);
  EXPECT_TRUE(s.Poll(0, kNow));
  EXPECT_EQ(http.enrol_calls, 1);
  EXPECT_EQ(store.cred.size(), 64u);
  EXPECT_TRUE(store.code.empty());
  EXPECT_NE(http.last_enrol_body.find(store.cred), std::string::npos);
  EXPECT_STREQ(s.token().password, "JWT.JWT.JWT");
}

TEST(DeviceSession, FailedEnrolKeepsCodeAndReusesCredential) {
  FakeStore store; store.code = "ENROLCODE";
  FakeHttp http; http.enrol_status = 503; FakeEntropy ent;
  DeviceSession s("dev1", &store, &http, &ent);
  s.Init();
  EXPECT_FALSE(s.Poll(0, kNow));
  EXPECT_EQ(store.code, "ENROLCODE");
  std::string first = store.cred;
  http.enrol_status = 200;
  EXPECT_FALSE(s.Poll(1000, kNow));  // inside retry wait
  EXPECT_EQ(http.enrol_calls, 1);
  EXPECT_TRUE(s.Poll(5000, kNow));
  EXPECT_EQ(store.cred, first);
}

TEST(DeviceSession, NoCredentialNoCodeDoesNothing) {
  FakeStore store; FakeHttp http; FakeEntropy ent;
  DeviceSession s("dev1", &store, &http, &ent);
  EXPECT_EQ(s.Init(), DeviceSession::Phase::kNeedsProvisioning);
  EXPECT_FALSE(s.Poll(0, kNow));
  EXPECT_EQ(http.enrol_calls + http.token_calls, 0);
}

TEST(DeviceSession, RenewsAtEightyPercentOfLifetime) {
  FakeStore store; store.cred = std::string(64, 'a');
  FakeHttp http; FakeEntropy ent;
  DeviceSession s("dev1", &store, &http, &ent);
  s.Init();
  EXPECT_TRUE(s.Poll(0, kNow));  // 100 s lifetime
  EXPECT_FALSE(s.Poll(79'000, kNow + 79));
  EXPECT_EQ(http.token_calls, 1);
  EXPECT_TRUE(s.Poll(80'000, kNow + 80));
  EXPECT_EQ(http.token_calls, 2);
}

// A day-long login, so only offer checks happen within the test window.
constexpr char kDayToken[] =
    "{\"username\":\"dev1\",\"password\":\"J\",\"expires_at\":1800086400}";
constexpr uint32_t kLatestCheckMs =
    DeviceSession::kCheckMinMs + DeviceSession::kCheckJitterMs;

TEST(DeviceSession, RequestedCheckRunsAtOnceWithoutNewLogin) {
  FakeStore store; store.cred = std::string(64, 'a');
  FakeHttp http; FakeEntropy ent; http.token_body = kDayToken;
  DeviceSession s("dev1", &store, &http, &ent);
  s.Init();
  EXPECT_TRUE(s.Poll(0, kNow));
  EXPECT_FALSE(s.Poll(1000, kNow + 1));
  s.RequestOfferCheck();
  EXPECT_FALSE(s.Poll(2000, kNow + 2));  // no reconnect
  EXPECT_EQ(s.TakeCheck(), DeviceSession::Check::kRequested);
  EXPECT_EQ(http.token_calls, 2);
  EXPECT_FALSE(s.Poll(3000, kNow + 3));  // one-shot
  EXPECT_EQ(s.TakeCheck(), DeviceSession::Check::kNone);
  EXPECT_EQ(http.token_calls, 2);
}

TEST(DeviceSession, ChecksPeriodicallyWithinFiveMinutes) {
  FakeStore store; store.cred = std::string(64, 'a');
  FakeHttp http; FakeEntropy ent; http.token_body = kDayToken;
  DeviceSession s("dev1", &store, &http, &ent);
  s.Init();
  EXPECT_TRUE(s.Poll(0, kNow));
  EXPECT_FALSE(s.Poll(DeviceSession::kCheckMinMs - 1, kNow + 179));
  EXPECT_EQ(http.token_calls, 1);
  EXPECT_FALSE(s.Poll(kLatestCheckMs, kNow + 240));
  EXPECT_EQ(s.TakeCheck(), DeviceSession::Check::kPeriodic);
  EXPECT_EQ(http.token_calls, 2);
  static_assert(kLatestCheckMs < 5 * 60'000);
}

TEST(DeviceSession, FailedChecksKeepTheirIntervalAndTheRenewalSchedule) {
  FakeStore store; store.cred = std::string(64, 'a');
  FakeHttp http; FakeEntropy ent; http.token_body = kDayToken;
  DeviceSession s("dev1", &store, &http, &ent);
  s.Init();
  EXPECT_TRUE(s.Poll(0, kNow));
  http.token_status = 503;
  for (uint32_t t = 1000; t <= 3600u * 1000; t += 1000) {
    EXPECT_FALSE(s.Poll(t, kNow + t / 1000));
  }
  EXPECT_LE(http.token_calls, 1 + 3600 / 180);
  EXPECT_EQ(s.TakeCheck(), DeviceSession::Check::kNone);
  EXPECT_EQ(s.schedule().consecutive_failures(), 0u);
}

TEST(DeviceSession, NoPeriodicChecksWhileRenewalIsBackingOff) {
  FakeStore store; store.cred = std::string(64, 'a');
  FakeHttp http; FakeEntropy ent;  // 100 s login
  DeviceSession s("dev1", &store, &http, &ent);
  s.Init();
  EXPECT_TRUE(s.Poll(0, kNow));
  http.token_status = 503;
  EXPECT_FALSE(s.Poll(80'000, kNow + 80));
  int calls = http.token_calls;
  EXPECT_FALSE(s.Poll(80'001, kNow + 80));
  EXPECT_EQ(http.token_calls, calls);
}

TEST(DeviceSession, RetriesWhileServiceDownThenRecovers) {
  FakeStore store; store.cred = std::string(64, 'a');
  FakeHttp http; FakeEntropy ent;
  DeviceSession s("dev1", &store, &http, &ent);
  s.Init();
  http.token_status = 503;
  uint32_t t = 0;
  int tries = 0;
  for (; t < 3600u * 1000; t += 1000) {
    if (s.Poll(t, kNow + t / 1000)) break;
    tries = http.token_calls;
  }
  EXPECT_GT(tries, 8);
  http.token_status = 200;
  uint32_t returned = t;
  bool got = false;
  for (; t < returned + 15u * 60'000; t += 1000) {
    if (s.Poll(t, kNow + t / 1000)) { got = true; break; }
  }
  EXPECT_TRUE(got);
}

TEST(DeviceSession, ParsesBrokerSizedToken) {
  // device-api tokens with five scoped permissions run to about 850 bytes.
  static char json[1200];
  static char jwt[901];
  memset(jwt, 'a', sizeof(jwt) - 1);
  snprintf(json, sizeof(json),
           "{\"username\":\"leaf-lab-prod:leaflab-ccdba79f5fac\","
           "\"password\":\"%s\",\"expires_at\":1800000000}",
           jwt);
  static deviceapi::TokenResponse r;
  ASSERT_TRUE(deviceapi::ParseTokenResponse(json, strlen(json), &r));
  EXPECT_EQ(strlen(r.password), sizeof(jwt) - 1);
}

TEST(DeviceSession, KeepsOptionalOffer) {
  FakeStore store; store.cred = std::string(64, 'a');
  FakeHttp http; FakeEntropy ent;
  http.token_body =
      "{\"username\":\"d\",\"password\":\"J\",\"expires_at\":1800000100,"
      "\"offer\":{\"build\":5,\"url\":\"https://x\"}}";
  DeviceSession s("dev1", &store, &http, &ent);
  s.Init();
  ASSERT_TRUE(s.Poll(0, kNow));
  ASSERT_NE(s.offer_json(), nullptr);
  EXPECT_STREQ(s.offer_json(), "{\"build\":5,\"url\":\"https://x\"}");
  EXPECT_STREQ(s.token().client_id, "d");
}

TEST(Wire, KeepsSignedLinkSizedOfferAndDropsOversizedOne) {
  static char json[4096];
  static char link[2001];
  static deviceapi::TokenResponse r;
  const char* fmt =
      "{\"username\":\"d\",\"password\":\"J\",\"expires_at\":1,"
      "\"offer\":{\"build\":5,\"url\":\"https://%s\"}}";
  memset(link, 'a', sizeof(link) - 1);
  link[700] = '\0';
  snprintf(json, sizeof(json), fmt, link);
  ASSERT_TRUE(deviceapi::ParseTokenResponse(json, strlen(json), &r));
  EXPECT_TRUE(r.has_offer);
  link[700] = 'a';
  snprintf(json, sizeof(json), fmt, link);
  ASSERT_TRUE(deviceapi::ParseTokenResponse(json, strlen(json), &r));
  EXPECT_FALSE(r.has_offer);
}

TEST(Wire, RejectsMalformedToken) {
  deviceapi::TokenResponse r;
  const char* bad = "{\"username\":\"d\"}";
  EXPECT_FALSE(deviceapi::ParseTokenResponse(bad, strlen(bad), &r));
}

TEST(Redactor, MasksSecrets) {
  Redactor red;
  char pw[] = "hunter22";
  red.Add(pw);
  char buf[] = "ssid=x pass=hunter22 again hunter22";
  EXPECT_TRUE(red.Contains(buf));
  EXPECT_EQ(red.Apply(buf), 2u);
  EXPECT_FALSE(red.Contains(buf));
  EXPECT_STREQ(buf, "ssid=x pass=******** again ********");
}

}  // namespace
}  // namespace firmware
