#pragma once

// Signed-image envelope: a fixed 160-byte header followed by the app image.
//   0  "LOTA"      magic
//   4  u8          format version (1)
//   5  u8          channel (0 prod, 1 dev)
//   6  u16         reserved (0)
//   8  u32 le      build number
//  12  u32 le      payload size
//  16  sha256[32]  payload digest
//  48  char[32]    hardware target, NUL padded
//  80  u8          signature length
//  81  sig[72]     DER ECDSA P-256/SHA-256 over bytes [0, 80)
// 153  zero padding to 160

#include <cstddef>
#include <cstdint>

#include "firmware/ota/ota_policy.h"

namespace firmware::ota {

inline constexpr size_t kHeaderSize = 160;
inline constexpr size_t kSignedLen = 80;
inline constexpr size_t kMaxSigLen = 72;
inline constexpr size_t kTargetLen = 32;

struct Envelope {
  Channel channel = Channel::kProd;
  uint32_t build = 0;
  uint32_t size = 0;
  uint8_t sha256[32] = {};
  char hardware_target[kTargetLen + 1] = {};
  uint8_t sig[kMaxSigLen] = {};
  size_t sig_len = 0;
};

// Parses a full kHeaderSize header. False on bad magic/version/channel/sig length.
bool ParseHeader(const uint8_t* hdr, Envelope* out);

}  // namespace firmware::ota
