#pragma once

#include <cstddef>

namespace firmware::network {

// Exactly two compiled-in roots; no general CA bundle, no leaf/intermediate pins.
inline constexpr size_t kTrustAnchorCount = 2;

struct TrustAnchor {
  const char* name;
  const char* pem;  // NUL-terminated PEM.
  size_t len;       // Includes the NUL.
};

// Array of kTrustAnchorCount slots, stable order (X1, YR).
const TrustAnchor* TrustAnchors();

// Writes all slots back-to-back plus a NUL into `out`. Returns bytes written
// (including NUL), or 0 if `cap` is too small.
size_t ConcatenatedTrustAnchors(char* out, size_t cap);

}  // namespace firmware::network
