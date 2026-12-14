#include "firmware/ota/envelope.h"

#include <cstring>

namespace firmware::ota {
namespace {
uint32_t Le32(const uint8_t* p) {
  return uint32_t{p[0]} | uint32_t{p[1]} << 8 | uint32_t{p[2]} << 16 |
         uint32_t{p[3]} << 24;
}
}  // namespace

bool ParseHeader(const uint8_t* h, Envelope* out) {
  if (std::memcmp(h, "LOTA", 4) != 0 || h[4] != 1) return false;
  if (h[5] > 1 || h[6] != 0 || h[7] != 0) return false;
  size_t sig_len = h[80];
  if (sig_len == 0 || sig_len > kMaxSigLen) return false;
  *out = Envelope{};
  out->channel = h[5] == 0 ? Channel::kProd : Channel::kDev;
  out->build = Le32(h + 8);
  out->size = Le32(h + 12);
  std::memcpy(out->sha256, h + 16, 32);
  std::memcpy(out->hardware_target, h + 48, kTargetLen);
  out->hardware_target[kTargetLen] = '\0';
  std::memcpy(out->sig, h + 81, sig_len);
  out->sig_len = sig_len;
  return true;
}

}  // namespace firmware::ota
