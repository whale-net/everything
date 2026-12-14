// Prints the compiled-in trust-anchor marker (used by the cross-check test).
#include <cstdio>

#include "firmware/network/trust_anchor_marker.h"

int main() {
  char m[firmware::network::kMarkerHexLen + 1];
  if (!firmware::network::CompiledTrustAnchorMarker(m, sizeof(m))) return 1;
  std::printf("%s\n", m);
  return 0;
}
