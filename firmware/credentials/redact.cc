#include "firmware/credentials/redact.h"

#include <cstring>

namespace firmware {

bool Redactor::Add(const char* secret) {
  if (secret == nullptr || strlen(secret) < kMinLen) return true;
  if (count_ >= kMaxSecrets) return false;
  secrets_[count_++] = secret;
  return true;
}

size_t Redactor::Apply(char* buf) const {
  size_t total = 0;
  for (size_t i = 0; i < count_; ++i) {
    size_t n = strlen(secrets_[i]);
    if (n < kMinLen) continue;  // value may have been erased since Add()
    for (char* p = strstr(buf, secrets_[i]); p != nullptr;
         p = strstr(p + n, secrets_[i])) {
      memset(p, '*', n);
      ++total;
    }
  }
  return total;
}

bool Redactor::Contains(const char* text) const {
  for (size_t i = 0; i < count_; ++i) {
    if (strlen(secrets_[i]) >= kMinLen && strstr(text, secrets_[i])) return true;
  }
  return false;
}

Redactor& GlobalRedactor() {
  static Redactor r;
  return r;
}

}  // namespace firmware
