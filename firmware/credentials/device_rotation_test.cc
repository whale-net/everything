// Credential rotation against a fake device-api that keeps the server's rule:
// a registered replacement becomes current at its first login.

#include <cstdio>
#include <cstring>
#include <string>

#include "firmware/credentials/device_api_wire.h"
#include "firmware/credentials/device_session.h"
#include "firmware/credentials/redact.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

constexpr int64_t kNow = 1800000000;
const std::string kOld(64, 'a');

// Allows a limited number of persistent side effects (storage writes and
// requests); everything after that is lost, as at a power cut.
struct RotationPower {
  int left = -1;  // -1 = unlimited
  bool Step() {
    if (left == 0) return false;
    if (left > 0) --left;
    return true;
  }
};

class RotationStore : public IIdentityStore {
 public:
  RotationPower* power = nullptr;
  std::string cred, code, pending;
  bool fail_save_cred = false, fail_save_pending = false;
  bool fail_erase_code = false, fail_erase_pending = false;

  bool LoadCredential(char* o, size_t c) override { return Load(cred, o, c); }
  bool LoadEnrolCode(char* o, size_t c) override { return Load(code, o, c); }
  bool LoadPendingCredential(char* o, size_t c) override {
    return Load(pending, o, c);
  }
  bool SaveCredential(const char* v) override {
    if (fail_save_cred || !power->Step()) return false;
    cred = v;
    return true;
  }
  bool SavePendingCredential(const char* v) override {
    if (fail_save_pending || !power->Step()) return false;
    pending = v;
    return true;
  }
  bool EraseEnrolCode() override {
    if (fail_erase_code || !power->Step()) return false;
    code.clear();
    return true;
  }
  bool ErasePendingCredential() override {
    if (pending.empty()) return true;
    if (fail_erase_pending || !power->Step()) return false;
    pending.clear();
    return true;
  }

 private:
  static bool Load(const std::string& v, char* o, size_t c) {
    if (v.empty()) return false;
    snprintf(o, c, "%s", v.c_str());
    return true;
  }
};

std::string Field(const std::string& body, const char* key) {
  std::string tag = std::string("\"") + key + "\":\"";
  size_t at = body.find(tag);
  if (at == std::string::npos) return "";
  at += tag.size();
  return body.substr(at, body.find('"', at) - at);
}

class RotationServer : public IHttpClient {
 public:
  RotationPower* power = nullptr;
  std::string current = kOld, pending;
  bool refuse_replace = false;
  int replace_down = 0;   // status returned by replace without effect
  int token_down = 0;     // status returned by token without effect
  bool lose_token_reply = false;  // token takes effect, the answer is lost
  int replace_calls = 0, token_calls = 0;
  std::string last_replace_body;

  bool Accepts(const std::string& c) const {
    return c == current || (!pending.empty() && c == pending);
  }

  int PostJson(const char* path, const char* body, char* r,
               size_t cap) override {
    r[0] = '\0';
    if (!power->Step()) return -1;
    std::string b = body;
    if (strcmp(path, "/v1/enrol") == 0) {
      current = Field(b, "credential");
      pending.clear();
      return 200;
    }
    if (strcmp(path, "/v1/credential/replace") == 0) {
      ++replace_calls;
      last_replace_body = b;
      if (replace_down != 0) return replace_down;
      if (refuse_replace || Field(b, "credential") != current) return 401;
      pending = Field(b, "new_credential");
      return 204;
    }
    ++token_calls;
    if (token_down != 0) return token_down;
    std::string c = Field(b, "credential");
    if (!Accepts(c)) return 401;
    if (c != current) {
      current = c;
      pending.clear();
    }
    if (lose_token_reply) return -1;
    snprintf(r, cap,
             "{\"username\":\"d\",\"password\":\"JWT.JWT.JWT\","
             "\"expires_at\":%lld}",
             static_cast<long long>(kNow + 100));
    return 200;
  }
};

class RotationEntropy : public IEntropy {
 public:
  uint8_t seed = 0;
  void Fill(uint8_t* o, size_t n) override {
    ++seed;
    for (size_t i = 0; i < n; ++i) o[i] = static_cast<uint8_t>(i * 7 + seed);
  }
};

struct Rig {
  RotationPower power;
  RotationStore store;
  RotationServer server;
  RotationEntropy entropy;
  Rig() {
    store.power = &power;
    server.power = &power;
    store.cred = kOld;
  }
  DeviceSession Boot() {
    DeviceSession s("dev1", &store, &server, &entropy);
    s.Init();
    return s;
  }
};

TEST(Rotation, StoresPendingBeforeSendingThenPromotes) {
  Rig rig;
  DeviceSession s = rig.Boot();
  ASSERT_TRUE(s.Poll(0, kNow));
  rig.server.replace_down = 503;
  rig.server.token_down = 503;
  s.RequestRotation();
  EXPECT_FALSE(s.Poll(1000, kNow + 1));
  std::string next = rig.store.pending;
  ASSERT_EQ(next.size(), 64u);
  EXPECT_NE(next, kOld);
  EXPECT_EQ(rig.store.cred, kOld);
  EXPECT_EQ(Field(rig.server.last_replace_body, "credential"), kOld);
  EXPECT_EQ(Field(rig.server.last_replace_body, "new_credential"), next);

  rig.server.replace_down = 0;
  rig.server.token_down = 0;
  s.RequestImmediateExchange();
  ASSERT_TRUE(s.Poll(2000, kNow + 2));
  EXPECT_EQ(rig.store.cred, next);
  EXPECT_STREQ(s.credential(), next.c_str());
  EXPECT_TRUE(rig.store.pending.empty());
  EXPECT_STREQ(s.pending_credential(), "");
  EXPECT_EQ(rig.server.current, next);
  EXPECT_FALSE(rig.server.Accepts(kOld));
}

TEST(Rotation, RepeatedRequestKeepsTheSameReplacement) {
  Rig rig;
  DeviceSession s = rig.Boot();
  rig.server.token_down = 503;
  s.RequestRotation();
  s.Poll(0, kNow);
  std::string first = rig.store.pending;
  s.RequestRotation();
  s.Poll(1000, kNow + 1);
  EXPECT_EQ(rig.store.pending, first);
  EXPECT_EQ(rig.entropy.seed, 1);
  EXPECT_EQ(rig.server.replace_calls, 2);  // a repeat forces a retry now
}

TEST(Rotation, BacksOffWhileServiceIsDown) {
  Rig rig;
  DeviceSession s = rig.Boot();
  rig.server.replace_down = 503;
  rig.server.token_down = 503;
  s.RequestRotation();
  EXPECT_FALSE(s.Poll(0, kNow));
  EXPECT_FALSE(s.Poll(1, kNow));
  EXPECT_EQ(rig.server.token_calls, 1);
  EXPECT_EQ(rig.store.cred, kOld);
  EXPECT_FALSE(rig.store.pending.empty());
}

TEST(Rotation, WaitsForClockWithPendingStored) {
  Rig rig;
  DeviceSession s = rig.Boot();
  s.RequestRotation();
  EXPECT_FALSE(s.Poll(0, 0));
  EXPECT_FALSE(rig.store.pending.empty());
  EXPECT_EQ(rig.server.replace_calls + rig.server.token_calls, 0);
  EXPECT_TRUE(s.Poll(1000, kNow));
  EXPECT_TRUE(rig.store.pending.empty());
}

TEST(Rotation, FailedPendingSaveSendsNothing) {
  Rig rig;
  DeviceSession s = rig.Boot();
  rig.store.fail_save_pending = true;
  s.RequestRotation();
  EXPECT_TRUE(s.Poll(0, kNow));  // ordinary exchange with the current one
  EXPECT_EQ(rig.server.replace_calls, 0);
  EXPECT_STREQ(s.pending_credential(), "");
  EXPECT_EQ(rig.server.current, kOld);
}

TEST(Rotation, RefusalKeepsCurrentAndDropsPending) {
  Rig rig;
  rig.server.refuse_replace = true;
  DeviceSession s = rig.Boot();
  s.RequestRotation();
  EXPECT_TRUE(s.Poll(0, kNow));  // logged in with the current one
  EXPECT_EQ(rig.store.cred, kOld);
  EXPECT_STREQ(s.credential(), kOld.c_str());
  EXPECT_TRUE(rig.store.pending.empty());
  EXPECT_STREQ(s.pending_credential(), "");
  EXPECT_EQ(rig.server.token_calls, 2);
}

TEST(Rotation, BothRefusedKeepsBoth) {
  Rig rig;
  rig.server.current = std::string(64, 'f');  // board no longer known
  DeviceSession s = rig.Boot();
  s.RequestRotation();
  EXPECT_FALSE(s.Poll(0, kNow));
  EXPECT_EQ(rig.store.cred, kOld);
  EXPECT_EQ(rig.store.pending.size(), 64u);
}

TEST(Rotation, CurrentUnreachableAfterRefusalKeepsPending) {
  // Pending gets 401, then the fallback login fails for another reason.
  class Flaky : public RotationServer {
   public:
    int PostJson(const char* path, const char* body, char* r,
                 size_t cap) override {
      if (strcmp(path, "/v1/token") == 0 && Field(body, "credential") == kOld) {
        return 503;
      }
      return RotationServer::PostJson(path, body, r, cap);
    }
  } server;
  Rig rig;
  server.power = &rig.power;
  server.refuse_replace = true;
  DeviceSession s("dev1", &rig.store, &server, &rig.entropy);
  s.Init();
  s.RequestRotation();
  EXPECT_FALSE(s.Poll(0, kNow));
  EXPECT_EQ(rig.store.cred, kOld);
  EXPECT_FALSE(rig.store.pending.empty());
}

TEST(Rotation, LostReplyAfterPromotionIsRecovered) {
  Rig rig;
  DeviceSession s = rig.Boot();
  rig.server.lose_token_reply = true;
  s.RequestRotation();
  EXPECT_FALSE(s.Poll(0, kNow));
  std::string next = rig.store.pending;
  EXPECT_EQ(rig.server.current, next);
  EXPECT_EQ(rig.store.cred, kOld);
  rig.server.lose_token_reply = false;
  s.RequestImmediateExchange();
  EXPECT_TRUE(s.Poll(1000, kNow + 1));
  EXPECT_EQ(rig.store.cred, next);
  EXPECT_TRUE(rig.store.pending.empty());
}

TEST(Rotation, FailedSaveAfterPromotionKeepsPendingAndRetries) {
  Rig rig;
  DeviceSession s = rig.Boot();
  rig.store.fail_save_cred = true;
  s.RequestRotation();
  EXPECT_TRUE(s.Poll(0, kNow));  // the new login is still usable
  std::string next = rig.store.pending;
  ASSERT_EQ(next.size(), 64u);
  EXPECT_EQ(rig.store.cred, kOld);
  EXPECT_STREQ(s.pending_credential(), next.c_str());
  EXPECT_FALSE(s.Poll(1000, kNow + 1));  // waits for the renewal

  rig.store.fail_save_cred = false;
  EXPECT_TRUE(s.Poll(80'000, kNow + 80));
  EXPECT_EQ(rig.store.cred, next);
  EXPECT_TRUE(rig.store.pending.empty());
}

TEST(Rotation, FailedSaveThenRebootStillRecovers) {
  Rig rig;
  rig.store.fail_save_cred = true;
  {
    DeviceSession s = rig.Boot();
    s.RequestRotation();
    s.Poll(0, kNow);
  }
  std::string next = rig.store.pending;
  rig.store.fail_save_cred = false;
  DeviceSession s = rig.Boot();
  EXPECT_TRUE(s.Poll(0, kNow));
  EXPECT_EQ(rig.store.cred, next);
  EXPECT_TRUE(rig.store.pending.empty());
}

TEST(Rotation, PendingEqualToCurrentIsErasedAtInit) {
  Rig rig;
  rig.store.pending = kOld;
  DeviceSession s = rig.Boot();
  EXPECT_TRUE(rig.store.pending.empty());
  EXPECT_STREQ(s.pending_credential(), "");
  EXPECT_TRUE(s.Poll(0, kNow));
  EXPECT_EQ(rig.server.replace_calls, 0);
}

TEST(Rotation, FailedEraseAfterPromotionIsCleanedAtNextBoot) {
  Rig rig;
  rig.store.fail_erase_pending = true;
  {
    DeviceSession s = rig.Boot();
    s.RequestRotation();
    EXPECT_TRUE(s.Poll(0, kNow));
  }
  EXPECT_EQ(rig.store.pending, rig.store.cred);
  rig.store.fail_erase_pending = false;
  rig.Boot();
  EXPECT_TRUE(rig.store.pending.empty());
}

// Cuts power after each successive side effect of a rotation, reboots, and
// checks the board always holds a credential the server accepts.
void SweepPowerCuts(bool refused) {
  // Save pending, replace, login, then save + erase (or login + erase).
  constexpr int kEffects = 5;
  for (int cut = 0; cut <= kEffects; ++cut) {
    Rig rig;
    rig.server.refuse_replace = refused;
    std::string next;
    {
      DeviceSession s = rig.Boot();
      ASSERT_TRUE(s.Poll(0, kNow));
      rig.power.left = cut;
      s.RequestRotation();
      s.Poll(1000, kNow + 1);
      next = rig.store.pending;
    }
    EXPECT_TRUE(rig.server.Accepts(rig.store.cred) ||
                rig.server.Accepts(rig.store.pending));
    if (cut == kEffects) EXPECT_EQ(rig.power.left, 0);

    rig.power.left = -1;
    DeviceSession s = rig.Boot();
    EXPECT_TRUE(s.Poll(0, kNow));
    EXPECT_EQ(rig.store.cred, rig.server.current);
    EXPECT_TRUE(rig.store.pending.empty());
    if (refused || cut == 0) {
      EXPECT_EQ(rig.store.cred, kOld);
    } else {
      EXPECT_NE(rig.store.cred, kOld);
      EXPECT_FALSE(rig.server.Accepts(kOld));
      if (!next.empty()) EXPECT_EQ(rig.store.cred, next);
    }
  }
}

TEST(Rotation, EveryPowerCutDuringPromotionRecovers) { SweepPowerCuts(false); }

TEST(Rotation, EveryPowerCutDuringRefusalRecovers) { SweepPowerCuts(true); }

TEST(Rotation, SurvivingEnrolCodeBlocksRotationUntilErased) {
  Rig rig;
  rig.store.cred.clear();
  rig.store.code = "ENROLCODE";
  rig.store.fail_erase_code = true;
  DeviceSession s = rig.Boot();
  ASSERT_TRUE(s.Poll(0, kNow));
  std::string first = rig.store.cred;
  ASSERT_EQ(rig.store.code, "ENROLCODE");

  s.RequestRotation();
  s.Poll(1000, kNow + 1);
  EXPECT_TRUE(rig.store.pending.empty());
  EXPECT_EQ(rig.server.replace_calls, 0);
  EXPECT_EQ(rig.store.cred, first);

  rig.store.fail_erase_code = false;
  s.RequestRotation();
  EXPECT_TRUE(s.Poll(2000, kNow + 2));
  EXPECT_TRUE(rig.store.code.empty());
  EXPECT_NE(rig.store.cred, first);
  EXPECT_EQ(rig.store.cred, rig.server.current);
}

TEST(Rotation, EnrolmentDiscardsStalePending) {
  Rig rig;
  rig.store.pending = std::string(64, 'b');
  rig.store.code = "ENROLCODE";
  DeviceSession s = rig.Boot();
  EXPECT_TRUE(s.Poll(0, kNow));
  EXPECT_TRUE(rig.store.pending.empty());
  EXPECT_EQ(rig.server.replace_calls, 0);
  EXPECT_EQ(rig.store.cred, kOld);
}

TEST(Rotation, RequestIgnoredBeforeEnrolment) {
  Rig rig;
  rig.store.cred.clear();
  DeviceSession s = rig.Boot();
  s.RequestRotation();
  EXPECT_FALSE(s.Poll(0, kNow));
  EXPECT_TRUE(rig.store.pending.empty());
  EXPECT_EQ(rig.entropy.seed, 0);
}

TEST(Rotation, ReplacementIsMaskedThoughRegisteredWhileEmpty) {
  Rig rig;
  DeviceSession s = rig.Boot();
  Redactor red;
  ASSERT_TRUE(red.Add(s.pending_credential()));
  char quiet[] = "nothing to hide";
  EXPECT_EQ(red.Apply(quiet), 0u);
  EXPECT_FALSE(red.Contains(quiet));

  rig.server.token_down = 503;
  s.RequestRotation();
  s.Poll(0, kNow);
  std::string line = "new=" + rig.store.pending;
  ASSERT_EQ(line.size(), 68u);
  EXPECT_TRUE(red.Contains(line.c_str()));
  EXPECT_EQ(red.Apply(line.data()), 1u);
  EXPECT_EQ(line, "new=" + std::string(64, '*'));
}

TEST(Redactor, MasksBufferFilledAfterAdd) {
  Redactor red;
  char secret[16] = {};
  ASSERT_TRUE(red.Add(secret));
  strcpy(secret, "abc");  // below kMinLen
  char shortbuf[] = "x=abc";
  EXPECT_EQ(red.Apply(shortbuf), 0u);
  strcpy(secret, "hunter22");
  char buf[] = "x=hunter22";
  EXPECT_TRUE(red.Contains(buf));
  EXPECT_EQ(red.Apply(buf), 1u);
  EXPECT_STREQ(buf, "x=********");
}

TEST(Wire, BuildsReplaceBody) {
  char out[256];
  size_t n = deviceapi::BuildReplaceBody(out, sizeof(out), "dev1", "old", "new");
  EXPECT_STREQ(out,
               "{\"device_id\":\"dev1\",\"credential\":\"old\","
               "\"new_credential\":\"new\"}");
  EXPECT_EQ(n, strlen(out));
}

TEST(Wire, ReplaceBodyFitsFullSizeValues) {
  char out[256];
  const std::string id(47, 'd'), a(64, 'a'), b(64, 'b');
  EXPECT_GT(deviceapi::BuildReplaceBody(out, sizeof(out), id.c_str(), a.c_str(),
                                        b.c_str()),
            0u);
}

TEST(Wire, ReplaceBodyRejectsBadInput) {
  char out[256];
  EXPECT_EQ(deviceapi::BuildReplaceBody(out, sizeof(out), "dev1", "", "new"),
            0u);
  EXPECT_EQ(deviceapi::BuildReplaceBody(out, sizeof(out), "dev1", "old", ""),
            0u);
  EXPECT_EQ(deviceapi::BuildReplaceBody(out, sizeof(out), "dev1", "old", "n\""),
            0u);
  EXPECT_EQ(deviceapi::BuildReplaceBody(out, sizeof(out), nullptr, "old", "n"),
            0u);
  EXPECT_EQ(deviceapi::BuildReplaceBody(out, 20, "dev1", "old", "new"), 0u);
}

}  // namespace
}  // namespace firmware
