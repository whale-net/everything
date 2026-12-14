#pragma once

#include <cstddef>

namespace firmware::network {

// Marker = first 12 bytes of SHA-256 over the canonical trust-anchor input,
// lower-case hex (24 chars). tools/firmware/trust_anchor_marker.py computes the
// same value for the release build.
inline constexpr size_t kMarkerHexLen = 24;

struct MarkerInput {
  const char* const* roots;  // NUL-terminated PEMs, in slot order.
  size_t root_count;
  const char* const* signing_keys;  // NUL-terminated public keys (PEM/hex).
  size_t key_count;
};

// Writes kMarkerHexLen chars plus NUL into out (cap >= kMarkerHexLen + 1).
// Returns false if cap is too small.
bool ComputeTrustAnchorMarker(const MarkerInput& in, char* out, size_t cap);

// Marker of the compiled-in roots and signing keys.
bool CompiledTrustAnchorMarker(char* out, size_t cap);

}  // namespace firmware::network
