#include "firmware/network/trust_anchor_marker.h"

#include <cstdint>
#include <cstdio>
#include <cstring>

#include "firmware/network/sha256.h"
#include "firmware/network/signing_keys.h"
#include "firmware/network/trust_anchors.h"

namespace firmware::network {
namespace {

// Each item is framed as "<tag>:<len>:" + bytes + "\n" so items cannot blur.
void AddItem(Sha256& h, const char* tag, const char* s) {
  char hdr[40];
  int n = std::snprintf(hdr, sizeof(hdr), "%s:%zu:", tag, std::strlen(s));
  h.Update(hdr, static_cast<size_t>(n));
  h.Update(s, std::strlen(s));
  h.Update("\n", 1);
}

}  // namespace

bool ComputeTrustAnchorMarker(const MarkerInput& in, char* out, size_t cap) {
  if (out == nullptr || cap < kMarkerHexLen + 1) return false;
  Sha256 h;
  static const char kDomain[] = "leaflab-trust-anchor-marker-v1\n";
  h.Update(kDomain, sizeof(kDomain) - 1);
  for (size_t i = 0; i < in.root_count; ++i) AddItem(h, "root", in.roots[i]);
  for (size_t i = 0; i < in.key_count; ++i) AddItem(h, "key", in.signing_keys[i]);
  uint8_t digest[32];
  h.Final(digest);
  static const char kHex[] = "0123456789abcdef";
  for (size_t i = 0; i < kMarkerHexLen / 2; ++i) {
    out[2 * i] = kHex[digest[i] >> 4];
    out[2 * i + 1] = kHex[digest[i] & 0xf];
  }
  out[kMarkerHexLen] = '\0';
  return true;
}

bool CompiledTrustAnchorMarker(char* out, size_t cap) {
  const char* roots[kTrustAnchorCount];
  const TrustAnchor* a = TrustAnchors();
  for (size_t i = 0; i < kTrustAnchorCount; ++i) roots[i] = a[i].pem;
  // Provisioned signing keys only; empty slots are skipped.
  const char* keys[kSigningKeyCount];
  size_t nkeys = 0;
  for (size_t i = 0; i < kSigningKeyCount; ++i) {
    if (SigningKey(i)[0] != '\0') keys[nkeys++] = SigningKey(i);
  }
  MarkerInput in{roots, kTrustAnchorCount, keys, nkeys};
  return ComputeTrustAnchorMarker(in, out, cap);
}

}  // namespace firmware::network
