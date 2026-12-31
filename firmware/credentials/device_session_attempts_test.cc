// What DeviceSession records about enrolment and token exchanges.

#include <cstdio>
#include <cstring>
#include <map>
#include <string>

#include "firmware/credentials/device_session.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

class AttemptsFakeStore : public IIdentityStore {
 public:
  std::string cred, code, pending;
  static bool Copy(const std::string& v, char* o, size_t c) {
    if (v.empty()) return false;
    snprintf(o, c, "%s", v.c_str());
    return true;
  }
  bool LoadCredential(char* o, size_t c) override { return Copy(cred, o, c); }
  bool SaveCredential(const char* v) override { cred = v; return true; }
  bool LoadEnrolCode(char* o, size_t c) override { return Copy(code, o, c); }
  bool EraseEnrolCode() override { code.clear(); return true; }
  bool LoadPendingCredential(char* o, size_t c) override {
    return Copy(pending, o, c);
  }
  bool SavePendingCredential(const char* v) override { pending = v; return true; }
  bool ErasePendingCredential() override { pending.clear(); return true; }
};

class AttemptsFakeHttp : public IHttpClient {
 public:
  int status = 200;
  int PostJson(const char*, const char*, char* r, size_t cap) override {
    snprintf(r, cap,
             "{\"username\":\"d\",\"password\":\"J\",\"expires_at\":1800000100}");
    return status;
  }
};

class AttemptsFakeEntropy : public IEntropy {
 public:
  void Fill(uint8_t* o, size_t n) override { memset(o, 7, n); }
};

class AttemptsFakeLog : public IAttemptLog {
 public:
  std::map<Attempt, AttemptResult> results;
  void Record(Attempt a, AttemptResult r) override { results[a] = r; }
  AttemptResult Last(Attempt a) override { return results[a]; }
};

constexpr int64_t kAttemptsNow = 1800000000;

struct StatusCase {
  int status;
  AttemptResult enrolment;
  AttemptResult token;
};

constexpr StatusCase kCases[] = {
    {-1, AttemptResult::kServerUnreachable, AttemptResult::kServerUnreachable},
    {400, AttemptResult::kCodeRefused, AttemptResult::kCredentialRefused},
    {401, AttemptResult::kCodeRefused, AttemptResult::kCredentialRefused},
    {403, AttemptResult::kCodeRefused, AttemptResult::kCredentialRefused},
    {503, AttemptResult::kServerError, AttemptResult::kServerError},
};

TEST(DeviceSessionAttempts, RecordsWhyEnrolmentFailed) {
  for (const StatusCase& c : kCases) {
    AttemptsFakeStore store;
    store.code = "CODE";
    AttemptsFakeHttp http;
    http.status = c.status;
    AttemptsFakeEntropy entropy;
    AttemptsFakeLog log;
    DeviceSession s("dev1", &store, &http, &entropy, &log);
    s.Init();
    s.Poll(0, kAttemptsNow);
    EXPECT_TRUE(log.results[Attempt::kEnrolment] == c.enrolment);
    EXPECT_TRUE(log.results[Attempt::kConnection] == AttemptResult::kNone);
  }
}

TEST(DeviceSessionAttempts, RecordsEnrolmentSuccess) {
  AttemptsFakeStore store;
  store.code = "CODE";
  AttemptsFakeHttp http;
  AttemptsFakeEntropy entropy;
  AttemptsFakeLog log;
  DeviceSession s("dev1", &store, &http, &entropy, &log);
  s.Init();
  s.Poll(0, kAttemptsNow);
  EXPECT_TRUE(log.results[Attempt::kEnrolment] == AttemptResult::kOk);
}

TEST(DeviceSessionAttempts, RecordsWhyTokenExchangeFailed) {
  for (const StatusCase& c : kCases) {
    AttemptsFakeStore store;
    store.cred = std::string(64, 'a');
    AttemptsFakeHttp http;
    http.status = c.status;
    AttemptsFakeEntropy entropy;
    AttemptsFakeLog log;
    DeviceSession s("dev1", &store, &http, &entropy, &log);
    s.Init();
    s.Poll(0, kAttemptsNow);
    EXPECT_TRUE(log.results[Attempt::kConnection] == c.token);
    EXPECT_TRUE(log.results[Attempt::kEnrolment] == AttemptResult::kNone);
  }
}

TEST(DeviceSessionAttempts, RecordsAFailedRotationExchange) {
  AttemptsFakeStore store;
  store.cred = std::string(64, 'a');
  store.pending = std::string(64, 'b');
  AttemptsFakeHttp http;
  http.status = 503;
  AttemptsFakeEntropy entropy;
  AttemptsFakeLog log;
  DeviceSession s("dev1", &store, &http, &entropy, &log);
  s.Init();
  s.Poll(0, kAttemptsNow);
  EXPECT_TRUE(log.results[Attempt::kConnection] == AttemptResult::kServerError);
}

}  // namespace
}  // namespace firmware
