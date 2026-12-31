#include "firmware/credentials/device_session.h"

#include <cstring>

#include "pw_log/log.h"

namespace firmware {
namespace {
constexpr char kHex[] = "0123456789abcdef";

// Writes a fresh random credential as hex; out holds kCredentialHexLen + 1.
void NewCredential(IEntropy* entropy, char* out) {
  uint8_t raw[DeviceSession::kCredentialHexLen / 2];
  entropy->Fill(raw, sizeof(raw));
  for (size_t i = 0; i < sizeof(raw); ++i) {
    out[2 * i] = kHex[raw[i] >> 4];
    out[2 * i + 1] = kHex[raw[i] & 0xf];
  }
  out[DeviceSession::kCredentialHexLen] = '\0';
  memset(raw, 0, sizeof(raw));
}

// refused is what a 4xx refusal of this request means.
AttemptResult Classify(int status, AttemptResult refused) {
  if (status <= 0) return AttemptResult::kServerUnreachable;
  if (status == 400 || status == 401 || status == 403) return refused;
  return AttemptResult::kServerError;
}
}  // namespace

DeviceSession::Phase DeviceSession::Init() {
  bool has_cred = store_->LoadCredential(credential_, sizeof(credential_)) &&
                  credential_[0] != '\0';
  bool has_code =
      store_->LoadEnrolCode(code_, sizeof(code_)) && code_[0] != '\0';
  if (!store_->LoadPendingCredential(pending_, sizeof(pending_))) {
    memset(pending_, 0, sizeof(pending_));
  } else if (strcmp(pending_, credential_) == 0) {
    DiscardPending();  // promoted and saved, but cut off before the erase
  }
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
    NewCredential(entropy_, credential_);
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
    Record(Attempt::kEnrolment,
           Classify(status, AttemptResult::kCodeRefused));
    enrol_retry_.OnFailure(now_ms);
    return false;
  }
  store_->EraseEnrolCode();
  memset(code_, 0, sizeof(code_));
  DiscardPending();  // the server drops its pending replacement on enrolment
  phase_ = Phase::kHasCredential;
  Record(Attempt::kEnrolment, AttemptResult::kOk);
  PW_LOG_INFO("Enrol: board enrolled");
  return true;
}

int DeviceSession::RequestToken(const char* credential) {
  char body[192];
  if (deviceapi::BuildTokenBody(body, sizeof(body), device_id_, credential) ==
      0) {
    return 0;
  }
  // Static: too large for the loop task stack.
  static char resp[4096];
  int status = http_->PostJson("/v1/token", body, resp, sizeof(resp));
  memset(body, 0, sizeof(body));
  if (status != 200) return status;
  static deviceapi::TokenResponse parsed;
  if (!deviceapi::ParseTokenResponse(resp, strlen(resp), &parsed)) return 0;
  token_ = parsed;
  return 200;
}

int DeviceSession::Exchange(const char* credential, uint32_t now_ms,
                            int64_t now_epoch_s) {
  int status = RequestToken(credential);
  if (status != 200) return status;
  int64_t life = now_epoch_s > 0 ? token_.expires_at - now_epoch_s : 0;
  schedule_.OnSuccess(now_ms, life);
  PW_LOG_INFO("Token: broker login renewed (%lld s)",
              static_cast<long long>(life));
  return 200;
}

bool DeviceSession::FetchToken(uint32_t now_ms, int64_t now_epoch_s) {
  int status = Exchange(credential_, now_ms, now_epoch_s);
  if (status == 200) return true;
  PW_LOG_WARN("Token: exchange failed (status %d), will retry", status);
  Record(Attempt::kConnection,
         Classify(status, AttemptResult::kCredentialRefused));
  schedule_.OnFailure(now_ms);
  return false;
}

void DeviceSession::StartRotation() {
  if (pending_[0] == '\0') {
    // A used enrolment code left in storage would re-enrol at next boot and
    // leave the board stuck, so it must be gone before the credential changes.
    char code[sizeof(code_)] = {};
    if (store_->LoadEnrolCode(code, sizeof(code)) && code[0] != '\0') {
      store_->EraseEnrolCode();
      memset(code, 0, sizeof(code));
      if (store_->LoadEnrolCode(code, sizeof(code)) && code[0] != '\0') {
        memset(code, 0, sizeof(code));
        PW_LOG_ERROR("Rotate: could not erase the used enrolment code");
        return;
      }
    }
    NewCredential(entropy_, pending_);
    // Persist before sending so a reset mid-rotation never loses the key.
    if (!store_->SavePendingCredential(pending_)) {
      PW_LOG_ERROR("Rotate: could not store the replacement credential");
      memset(pending_, 0, sizeof(pending_));
      return;
    }
  }
  force_exchange_ = true;
}

bool DeviceSession::Rotate(uint32_t now_ms, int64_t now_epoch_s) {
  char body[256];
  if (deviceapi::BuildReplaceBody(body, sizeof(body), device_id_, credential_,
                                  pending_) != 0) {
    char resp[128];
    // The result is not needed: a refusal here can mean the replacement is
    // already current, and only logging in with it tells.
    http_->PostJson("/v1/credential/replace", body, resp, sizeof(resp));
    memset(body, 0, sizeof(body));
  }
  int status = Exchange(pending_, now_ms, now_epoch_s);
  if (status == 200) {
    if (!store_->SaveCredential(pending_)) {
      PW_LOG_ERROR("Rotate: could not store the new credential, will retry");
      return true;
    }
    memcpy(credential_, pending_, sizeof(credential_));
    DiscardPending();
    PW_LOG_INFO("Rotate: credential replaced");
    return true;
  }
  if (status == 401) {
    status = Exchange(credential_, now_ms, now_epoch_s);
    if (status == 200) {
      DiscardPending();
      PW_LOG_WARN("Rotate: replacement refused, keeping current credential");
      return true;
    }
  }
  PW_LOG_WARN("Rotate: exchange failed (status %d), will retry", status);
  Record(Attempt::kConnection,
         Classify(status, AttemptResult::kCredentialRefused));
  schedule_.OnFailure(now_ms);
  return false;
}

void DeviceSession::DiscardPending() {
  if (!store_->ErasePendingCredential()) {
    PW_LOG_WARN("Rotate: could not erase the pending credential");
  }
  memset(pending_, 0, sizeof(pending_));
}

bool DeviceSession::Poll(uint32_t now_ms, int64_t now_epoch_s) {
  if (phase_ == Phase::kNeedsProvisioning) return false;
  if (phase_ == Phase::kEnrolling) {
    if (!enrol_retry_.Due(now_ms) || !Enrol(now_ms)) return false;
  }
  if (rotation_requested_) {
    rotation_requested_ = false;
    StartRotation();
  }
  if (now_epoch_s <= 0) return false;  // lifetime unknown until SNTP sets clock
  bool rotating = pending_[0] != '\0';
  if (force_exchange_ || schedule_.Due(now_ms) ||
      (check_requested_ && (rotating || !schedule_.has_token()))) {
    force_exchange_ = false;
    check_requested_ = false;  // a new login carries any offer
    bool fresh = rotating ? Rotate(now_ms, now_epoch_s)
                          : FetchToken(now_ms, now_epoch_s);
    if (fresh) ScheduleCheck(now_ms);
    return fresh;
  }
  if (rotating || !schedule_.has_token()) return false;
  // While renewal is failing its own backoff already polls the service.
  bool periodic = schedule_.consecutive_failures() == 0 &&
                  static_cast<int32_t>(now_ms - next_check_ms_) >= 0;
  if (!check_requested_ && !periodic) return false;
  Check kind = check_requested_ ? Check::kRequested : Check::kPeriodic;
  check_requested_ = false;
  ScheduleCheck(now_ms);
  int status = RequestToken(credential_);
  if (status == 200) {
    check_done_ = kind;
  } else {
    PW_LOG_WARN("Token: offer check failed (status %d)", status);
  }
  return false;
}

void DeviceSession::ScheduleCheck(uint32_t now_ms) {
  uint32_t r = 0;
  entropy_->Fill(reinterpret_cast<uint8_t*>(&r), sizeof(r));
  next_check_ms_ = now_ms + kCheckMinMs + r % (kCheckJitterMs + 1);
}

}  // namespace firmware
