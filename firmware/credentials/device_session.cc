#include "firmware/credentials/device_session.h"

#include <cstring>

#include "pw_log/log.h"

namespace firmware {
namespace {
constexpr char kHex[] = "0123456789abcdef";
}  // namespace

DeviceSession::Phase DeviceSession::Init() {
  bool has_cred = store_->LoadCredential(credential_, sizeof(credential_)) &&
                  credential_[0] != '\0';
  bool has_code =
      store_->LoadEnrolCode(code_, sizeof(code_)) && code_[0] != '\0';
  if (has_code) {
    // A stored credential with a surviving code means a prior enrol was cut
    // short; re-send the same credential rather than minting another.
    phase_ = Phase::kEnrolling;
  } else if (has_cred) {
    phase_ = Phase::kHasCredential;
  } else {
    phase_ = Phase::kNeedsProvisioning;
  }
  return phase_;
}

bool DeviceSession::Enrol(uint32_t now_ms) {
  if (credential_[0] == '\0') {
    uint8_t raw[kCredentialHexLen / 2];
    entropy_->Fill(raw, sizeof(raw));
    for (size_t i = 0; i < sizeof(raw); ++i) {
      credential_[2 * i] = kHex[raw[i] >> 4];
      credential_[2 * i + 1] = kHex[raw[i] & 0xf];
    }
    credential_[kCredentialHexLen] = '\0';
    // Persist before sending so a reset mid-enrol never loses the key.
    if (!store_->SaveCredential(credential_)) {
      PW_LOG_ERROR("Enrol: could not store device credential");
      memset(credential_, 0, sizeof(credential_));
      enrol_retry_.OnFailure(now_ms);
      return false;
    }
  }
  char body[192];
  if (deviceapi::BuildEnrolBody(body, sizeof(body), device_id_, code_,
                                credential_) == 0) {
    PW_LOG_ERROR("Enrol: request could not be built");
    enrol_retry_.OnFailure(now_ms);
    return false;
  }
  char resp[128];
  int status = http_->PostJson("/v1/enrol", body, resp, sizeof(resp));
  memset(body, 0, sizeof(body));
  if (status != 200 && status != 201) {
    PW_LOG_WARN("Enrol: refused or unreachable (status %d), will retry",
                status);
    enrol_retry_.OnFailure(now_ms);
    return false;
  }
  store_->EraseEnrolCode();
  memset(code_, 0, sizeof(code_));
  phase_ = Phase::kHasCredential;
  PW_LOG_INFO("Enrol: board enrolled");
  return true;
}

bool DeviceSession::FetchToken(uint32_t now_ms, int64_t now_epoch_s) {
  char body[192];
  if (deviceapi::BuildTokenBody(body, sizeof(body), device_id_, credential_) ==
      0) {
    schedule_.OnFailure(now_ms);
    return false;
  }
  // Static: too large for the loop task stack.
  static char resp[2560];
  int status = http_->PostJson("/v1/token", body, resp, sizeof(resp));
  memset(body, 0, sizeof(body));
  static deviceapi::TokenResponse parsed;
  if (status != 200 ||
      !deviceapi::ParseTokenResponse(resp, strlen(resp), &parsed)) {
    PW_LOG_WARN("Token: exchange failed (status %d), will retry", status);
    schedule_.OnFailure(now_ms);
    return false;
  }
  token_ = parsed;
  int64_t life = now_epoch_s > 0 ? parsed.expires_at - now_epoch_s : 0;
  schedule_.OnSuccess(now_ms, life);
  PW_LOG_INFO("Token: broker login renewed (%lld s)",
              static_cast<long long>(life));
  return true;
}

bool DeviceSession::Poll(uint32_t now_ms, int64_t now_epoch_s) {
  if (phase_ == Phase::kNeedsProvisioning) return false;
  if (phase_ == Phase::kEnrolling) {
    if (!enrol_retry_.Due(now_ms) || !Enrol(now_ms)) return false;
  }
  if (now_epoch_s <= 0) return false;  // lifetime unknown until SNTP sets clock
  if (!force_exchange_ && !schedule_.Due(now_ms)) return false;
  force_exchange_ = false;
  return FetchToken(now_ms, now_epoch_s);
}

}  // namespace firmware
