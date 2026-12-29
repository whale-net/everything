#pragma once

// ESP32 OTA client: download the offered image over verified TLS into the
// inactive slot, verify, restart into it, and confirm or roll back after boot.
// Device-only; the decision logic lives in updater.h (host-tested).

#include <cstdint>

namespace firmware::ota {

class Esp32Ota {
 public:
  // Both are compiled into the image.
  Esp32Ota(const char* hardware_target, uint32_t running_build)
      : target_(hardware_target), running_build_(running_build) {}

  // Call once from setup(); detects whether this boot is a pending-verify
  // image and starts the 5-minute window.
  void OnBoot(uint32_t now_ms);

  // True while the running image is unconfirmed and may still be rolled back.
  bool pending_verify() const { return pending_; }

  // Progress signals for the deferred mark-valid.
  void NoteClockSet() { clock_ = true; }
  void NoteTokenObtained() { token_ = true; }
  void NoteBrokerConnected() { broker_ = true; }

  // Call from loop(): confirms the running image or rolls back at the deadline.
  void Tick(uint32_t now_ms);

  // Handles the offer object of a token response; restarts on install.
  // dev-update mode is read only from local NVS, never from the offer.
  // `unprompted` marks a periodic check (see Updater::Handle). Returns true if
  // a failed update result was recorded and should be reported.
  bool HandleOffer(const char* offer_json, bool unprompted);

 private:
  const char* target_;
  uint32_t running_build_;
  bool pending_ = false;
  bool clock_ = false, token_ = false, broker_ = false;
  uint32_t boot_ms_ = 0;
  uint32_t tried_build_ = 0;
  bool decided_ = false;
};

}  // namespace firmware::ota
