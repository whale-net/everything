#include "firmware/ota/esp32_ota.h"

#include <Arduino.h>
#include <Preferences.h>
#include <WiFiClientSecure.h>
#include <esp_ota_ops.h>
#include <esp_system.h>
#include <mbedtls/pk.h>
#include <mbedtls/sha256.h>

#include <cstdlib>
#include <cstring>

#include "firmware/network/signing_keys.h"
#include "firmware/network/tls_gate.h"
#include "firmware/network/trust_anchors.h"
#include "firmware/ota/offer.h"
#include "firmware/ota/updater.h"
#include "pw_log/log.h"

// Stops the Arduino core confirming a new image at startup, so it stays
// pending until Tick() sees it reconnect and can otherwise be rolled back.
extern "C" bool verifyRollbackLater() { return true; }

namespace firmware::ota {
namespace {

class EspSlotWriter final : public ISlotWriter {
 public:
  size_t Capacity() override {
    const esp_partition_t* p = esp_ota_get_next_update_partition(nullptr);
    return p ? p->size : 0;
  }
  bool Begin(uint32_t size) override {
    part_ = esp_ota_get_next_update_partition(nullptr);
    return part_ && esp_ota_begin(part_, size, &handle_) == ESP_OK;
  }
  bool Write(const uint8_t* d, size_t n) override {
    return esp_ota_write(handle_, d, n) == ESP_OK;
  }
  bool Commit() override {
    // esp_ota_end validates the image; the new slot boots pending-verify.
    return esp_ota_end(handle_) == ESP_OK &&
           esp_ota_set_boot_partition(part_) == ESP_OK;
  }
  void Abort() override { esp_ota_abort(handle_); }

 private:
  const esp_partition_t* part_ = nullptr;
  esp_ota_handle_t handle_ = 0;
};

class MbedtlsVerifier final : public ISignatureVerifier {
 public:
  bool Verify(size_t slot, const uint8_t* msg, size_t msg_len, const uint8_t* sig,
              size_t sig_len) override {
    const char* pem = network::SigningKey(slot);
    if (pem[0] == '\0') return false;  // unprovisioned slot
    uint8_t hash[32];
    if (mbedtls_sha256(msg, msg_len, hash, 0) != 0) return false;
    mbedtls_pk_context pk;
    mbedtls_pk_init(&pk);
    bool ok = mbedtls_pk_parse_public_key(
                  &pk, reinterpret_cast<const unsigned char*>(pem),
                  std::strlen(pem) + 1) == 0 &&
              mbedtls_pk_verify(&pk, MBEDTLS_MD_SHA256, hash, sizeof(hash), sig,
                                sig_len) == 0;
    mbedtls_pk_free(&pk);
    return ok;
  }
};

// Splits "https://host/path?query" into host and path (in place buffers).
bool SplitUrl(const char* url, char* host, size_t hcap, const char** path) {
  static const char kScheme[] = "https://";
  if (std::strncmp(url, kScheme, sizeof(kScheme) - 1) != 0) return false;
  const char* h = url + sizeof(kScheme) - 1;
  const char* slash = std::strchr(h, '/');
  if (!slash) return false;
  size_t n = static_cast<size_t>(slash - h);
  if (n == 0 || n >= hcap) return false;
  std::memcpy(host, h, n);
  host[n] = '\0';
  *path = slash;
  return true;
}

// HTTPS GET verified against the compiled-in roots; the URL is never logged.
class HttpsDownloader final : public IDownloader {
 public:
  bool Download(const char* url, Receiver* sink) override {
    static char roots[4096];
    char host[96];
    const char* path = nullptr;
    if (!SplitUrl(url, host, sizeof(host), &path)) return false;
    if (time(nullptr) < network::kMinValidEpochSec) return false;
    if (network::ConcatenatedTrustAnchors(roots, sizeof(roots)) == 0) return false;
    WiFiClientSecure client;
    client.setCACert(roots);
    client.setTimeout(15000);  // milliseconds
    if (!client.connect(host, 443)) return false;
    client.printf("GET %s HTTP/1.0\r\nHost: %s\r\nConnection: close\r\n\r\n", path,
                  host);
    String line = client.readStringUntil('\n');
    int status = line.length() > 12 ? line.substring(9, 12).toInt() : -1;
    if (status != 200) {
      client.stop();
      return false;
    }
    while (client.connected() || client.available()) {
      line = client.readStringUntil('\n');
      if (line == "\r" || line.length() == 0) break;
    }
    uint8_t buf[1024];
    uint32_t last_data = millis();
    while (client.connected() || client.available()) {
      int n = client.read(buf, sizeof(buf));
      if (n <= 0) {
        if (millis() - last_data > 15000) break;
        delay(5);
        continue;
      }
      last_data = millis();
      if (!sink->Feed(buf, static_cast<size_t>(n))) break;
      if (sink->state() == Receiver::State::kDone) break;
    }
    client.stop();
    return true;  // completeness is judged by the receiver
  }
};

class DelaySleeper final : public ISleeper {
 public:
  void SleepMs(uint32_t ms) override { delay(ms); }
};

// NVS: "update" {rb_build, rb_retries, last_result, last_reason, pend_build,
// pend_ch, dev_ota}; "identity" {ar_mark}. dev_ota is read-only here.
class NvsOtaStore final : public IOtaStore {
 public:
  RollbackTracker LoadTracker() override {
    Preferences p;
    uint32_t b = 0;
    int r = 0;
    if (p.begin("update", true)) {
      b = p.getString("rb_build", "0").toInt();
      r = p.getString("rb_retries", "0").toInt();
      p.end();
    }
    return RollbackTracker(b, r);
  }
  void SaveTracker(const RollbackTracker& t) override {
    Preferences p;
    if (!p.begin("update", false)) return;
    p.putString("rb_build", String(t.build()));
    p.putString("rb_retries", String(t.retries()));
    p.end();
  }
  void SaveResult(Result r, const char* reason) override {
    Preferences p;
    if (!p.begin("update", false)) return;
    p.putString("last_result", String(static_cast<int>(r)));
    p.putString("last_reason", reason);
    p.end();
  }
  void SavePending(const PendingInfo& pi) override {
    Preferences p;
    if (!p.begin("update", false)) return;
    p.putString("pend_build", String(pi.valid ? pi.build : 0));
    p.putString("pend_ch", pi.channel == Channel::kDev ? "1" : "0");
    p.end();
  }
  PendingInfo LoadPending() override {
    PendingInfo pi;
    Preferences p;
    if (p.begin("update", true)) {
      pi.build = p.getString("pend_build", "0").toInt();
      pi.channel = p.getString("pend_ch", "0") == "1" ? Channel::kDev : Channel::kProd;
      pi.valid = pi.build != 0;
      p.end();
    }
    return pi;
  }
  void RaiseMark(uint32_t build) override {
    Preferences p;
    if (!p.begin("identity", false)) return;
    uint32_t cur = std::strtoul(p.getString("ar_mark", "0").c_str(), nullptr, 10);
    if (build > cur) p.putString("ar_mark", String(build));
    p.end();
  }
};

BoardState LoadBoardState(const char* target) {
  BoardState b;
  b.hardware_target = target;
  Preferences id;
  if (id.begin("identity", true)) {
    b.anti_rollback_mark = std::strtoul(id.getString("ar_mark", "0").c_str(), nullptr, 10);
    id.end();
  }
  Preferences up;
  if (up.begin("update", true)) {
    b.dev_ota = up.getString("dev_ota", "0") == "1";
    up.end();
  }
  return b;
}

}  // namespace

void Esp32Ota::OnBoot(uint32_t now_ms) {
  boot_ms_ = now_ms;
  esp_ota_img_states_t st;
  pending_ = esp_ota_get_state_partition(esp_ota_get_running_partition(), &st) ==
                 ESP_OK &&
             st == ESP_OTA_IMG_PENDING_VERIFY;
  if (pending_) PW_LOG_INFO("Pending-verify image: 5 minute window started");
}

void Esp32Ota::Tick(uint32_t now_ms) {
  if (decided_) return;
  PendingVerify pv(pending_, boot_ms_);
  if (clock_) pv.NoteClockSet();
  if (token_) pv.NoteTokenObtained();
  if (broker_) pv.NoteBrokerConnected();
  PendingVerify::Action a = pv.Poll(now_ms);
  if (a == PendingVerify::Action::kNone) return;
  decided_ = true;
  NvsOtaStore store;
  PendingInfo info = store.LoadPending();
  ApplyPendingDecision(&store, info, a);
  if (a == PendingVerify::Action::kMarkValid) {
    esp_ota_mark_app_valid_cancel_rollback();
    pending_ = false;
    PW_LOG_INFO("New image confirmed");
  } else {
    PW_LOG_ERROR("New image did not reconnect in time; rolling back");
    esp_ota_mark_app_invalid_rollback_and_reboot();
  }
}

bool Esp32Ota::HandleOffer(const char* offer_json, bool unprompted) {
  if (pending_ || offer_json == nullptr) return false;  // settle the new image first
  ParsedOffer parsed;
  if (!ParseOffer(offer_json, &parsed)) {
    PW_LOG_WARN("Ignoring malformed firmware offer");
    return false;
  }
  static EspSlotWriter slot;
  static MbedtlsVerifier verifier;
  static HttpsDownloader dl;
  static DelaySleeper sleeper;
  static NvsOtaStore store;
  Updater u(&store, &dl, &sleeper, &slot, &verifier, &tried_build_);
  OfferInfo o{parsed.build, parsed.size, parsed.url};
  BoardState board = LoadBoardState(target_);
  board.running_build = running_build_;
  switch (u.Handle(board, o, unprompted)) {
    case Outcome::kInstalled:
      PW_LOG_INFO("Image installed; restarting");
      delay(200);
      esp_restart();
      break;
    case Outcome::kRejected:
      PW_LOG_WARN("Firmware offer rejected");
      return true;
    case Outcome::kDownloadFailed:
      PW_LOG_WARN("Firmware download failed; will retry at next renewal");
      return true;
    case Outcome::kSkippedRollbackLimit:
      PW_LOG_INFO("Offered build previously rolled back; skipped");
      break;
    case Outcome::kSkippedRunning:
    case Outcome::kSkippedAlreadyTried:
      break;
  }
  return false;
}

}  // namespace firmware::ota
