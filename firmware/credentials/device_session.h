#pragma once

// Board-side client for leaflab-device-api: self-enrolment with a code, then
// periodic broker-login (JWT) exchange. Platform I/O is injected so the logic
// runs on the host.

#include <cstddef>
#include <cstdint>

#include "firmware/credentials/attempt_result.h"
#include "firmware/credentials/device_api_wire.h"
#include "firmware/network/token_schedule.h"

namespace firmware {

class IEntropy {
 public:
  virtual ~IEntropy() = default;
  virtual void Fill(uint8_t* out, size_t len) = 0;
};

// Identity partition + enrolment-code storage.
class IIdentityStore {
 public:
  virtual ~IIdentityStore() = default;
  // Copy the device credential (hex) into out; false if none stored.
  virtual bool LoadCredential(char* out, size_t cap) = 0;
  virtual bool SaveCredential(const char* credential) = 0;
  virtual bool LoadEnrolCode(char* out, size_t cap) = 0;
  virtual bool EraseEnrolCode() = 0;
  // Replacement credential awaiting promotion, stored beside the current one.
  // Load returns false if none. Erase is true once none is stored.
  virtual bool LoadPendingCredential(char* out, size_t cap) = 0;
  virtual bool SavePendingCredential(const char* credential) = 0;
  virtual bool ErasePendingCredential() = 0;
};

class IHttpClient {
 public:
  virtual ~IHttpClient() = default;
  // POSTs a JSON body; returns the HTTP status, or <= 0 on transport failure.
  // The response body is written NUL-terminated into resp.
  virtual int PostJson(const char* path, const char* body, char* resp,
                       size_t resp_cap) = 0;
};

class DeviceSession {
 public:
  static constexpr size_t kCredentialHexLen = 64;  // 32 random bytes
  // An offer check runs every kCheckMinMs plus up to kCheckJitterMs, so a
  // board that misses its nudge still starts within five minutes.
  static constexpr uint32_t kCheckMinMs = 3 * 60'000;
  static constexpr uint32_t kCheckJitterMs = 60'000;

  // A token exchange made only to look for an offer; the broker login in use
  // stays. kRequested was asked for, kPeriodic was not.
  enum class Check : uint8_t { kNone, kPeriodic, kRequested };

  enum class Phase : uint8_t {
    kNeedsProvisioning,  // no credential and no enrolment code
    kEnrolling,          // code present, enrol not yet accepted
    kHasCredential,      // enrolled; token exchange applies
  };

  // attempts, if given, is told how enrolment and token exchanges went.
  DeviceSession(const char* device_id, IIdentityStore* store, IHttpClient* http,
                IEntropy* entropy, IAttemptLog* attempts = nullptr)
      : device_id_(device_id),
        store_(store),
        http_(http),
        entropy_(entropy),
        attempts_(attempts) {}

  // Resolves the starting phase from storage.
  Phase Init();

  // Drives enrolment and token renewal. Call from loop() with a monotonic
  // ms clock and the current unix time (0 if unknown). Returns true when a
  // new broker login was just obtained (caller reconnects with it). May
  // instead run an offer check, reported by TakeCheck().
  bool Poll(uint32_t now_ms, int64_t now_epoch_s);

  // Makes the next Poll() check for an offer now (OTA nudge). A board with no
  // login yet fetches one instead. Ignored until the board is enrolled.
  void RequestOfferCheck() { check_requested_ = true; }

  // The kind of offer check the last Poll() completed, if any; clears it.
  Check TakeCheck() {
    Check c = check_done_;
    check_done_ = Check::kNone;
    return c;
  }

  // Asks the next exchange to move to a new credential (operator command).
  // Ignored until the board is enrolled. If a rotation is already in flight
  // it is retried with the same replacement.
  void RequestRotation() {
    if (phase_ == Phase::kHasCredential) rotation_requested_ = true;
  }

  Phase phase() const { return phase_; }
  const deviceapi::TokenResponse& token() const { return token_; }
  // Optional offer from the last token response; nullptr if none.
  const char* offer_json() const { return token_.has_offer ? token_.offer : nullptr; }
  const char* credential() const { return credential_; }
  const char* pending_credential() const { return pending_; }
  const char* enrol_code() const { return code_; }
  const network::TokenSchedule& schedule() const { return schedule_; }

 private:
  bool Enrol(uint32_t now_ms);
  bool FetchToken(uint32_t now_ms, int64_t now_epoch_s);
  // Generates and stores a replacement, unless one is already pending.
  void StartRotation();
  // Registers the pending credential and tries to log in with it, falling
  // back to the current one if it is refused.
  bool Rotate(uint32_t now_ms, int64_t now_epoch_s);
  // One /v1/token call; adopts the login and returns 200 on success,
  // otherwise the HTTP status (<= 0 if there is no usable answer).
  int Exchange(const char* credential, uint32_t now_ms, int64_t now_epoch_s);
  // One /v1/token call into token_, leaving the renewal schedule alone.
  int RequestToken(const char* credential);
  void ScheduleCheck(uint32_t now_ms);
  void DiscardPending();
  void Record(Attempt attempt, AttemptResult result) {
    if (attempts_ != nullptr) attempts_->Record(attempt, result);
  }

  const char* device_id_;
  IIdentityStore* store_;
  IHttpClient* http_;
  IEntropy* entropy_;
  IAttemptLog* attempts_;
  bool force_exchange_ = false;
  bool check_requested_ = false;
  Check check_done_ = Check::kNone;
  uint32_t next_check_ms_ = 0;
  bool rotation_requested_ = false;
  Phase phase_ = Phase::kNeedsProvisioning;
  char credential_[kCredentialHexLen + 1] = {};
  char pending_[kCredentialHexLen + 1] = {};  // "" = no rotation in flight
  char code_[33] = {};
  deviceapi::TokenResponse token_;
  network::TokenSchedule schedule_;
  network::TokenSchedule enrol_retry_;
};

}  // namespace firmware
