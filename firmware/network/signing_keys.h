#pragma once

#include <cstddef>

namespace firmware::network {

// OTA signing public keys (ECDSA P-256, PEM). Slots 0-1 are production;
// slot 2 is the dev key, honoured only when dev-update mode is on.
// An empty string marks an unprovisioned slot, which never verifies.
inline constexpr size_t kSigningKeyCount = 3;
inline constexpr size_t kDevKeySlot = 2;

const char* SigningKey(size_t slot);

}  // namespace firmware::network
