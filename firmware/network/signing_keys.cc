// Compiled-in OTA signing public keys. Contents feed the trust-anchor marker.
#include "firmware/network/signing_keys.h"

namespace firmware::network {
namespace {

// Production slots are filled by the release build; empty = unprovisioned.
constexpr char kProdKey0[] = "";
constexpr char kProdKey1[] = "";

// Dev key: private half stays on the operator workstation.
constexpr char kDevKey[] =
    "-----BEGIN PUBLIC KEY-----\n"
    "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEXaVJKPpr/wghxZOhVGOLPvi+USgd\n"
    "eHgSy6nej6nq4hDTajyVPVIqgUhgUW1ZqdAxZAtu61V1aFlRDGm2sj0a6w==\n"
    "-----END PUBLIC KEY-----\n";

}  // namespace

const char* SigningKey(size_t slot) {
  switch (slot) {
    case 0: return kProdKey0;
    case 1: return kProdKey1;
    case 2: return kDevKey;
    default: return "";
  }
}

}  // namespace firmware::network
