#pragma once

// Masks registered secrets (credential, JWT, enrolment code, Wi-Fi and SoftAP
// passwords) in text before it reaches the serial log or a publish.

#include <cstddef>

namespace firmware {

class Redactor {
 public:
  static constexpr size_t kMaxSecrets = 8;
  static constexpr size_t kMinLen = 4;

  // Registers a secret by pointer (must outlive the Redactor or be re-added);
  // returns false when full. The buffer may be empty now and filled later;
  // values shorter than kMinLen are not masked.
  bool Add(const char* secret);
  void Clear() { count_ = 0; }

  // Replaces every occurrence of each secret in `buf` (NUL-terminated,
  // in place) with '*'. Returns the number of replacements.
  size_t Apply(char* buf) const;

  // True if `text` contains any registered secret.
  bool Contains(const char* text) const;

 private:
  const char* secrets_[kMaxSecrets] = {};
  size_t count_ = 0;
};

// Process-wide redactor used by device-side logging/publish wrappers.
Redactor& GlobalRedactor();

}  // namespace firmware
