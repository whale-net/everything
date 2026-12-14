// Compiled-in OTA signing public keys. Contents feed the trust-anchor marker.
#include "firmware/network/signing_keys.h"

namespace firmware::network {
namespace {

// Prod slot 0 is the active key; slot 1 is reserved for rotation. Private
// halves are held offline.
constexpr char kProdKey0[] =
    "-----BEGIN PUBLIC KEY-----\n"
    "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEwSkST4rVWKd/2QmHxBDt/8tbAHhP\n"
    "kdiiG+IIoA3tQoz0LmvmN4jF+rLMUc02ExletK6fPIKJiW4lZKxVNw0A4Q==\n"
    "-----END PUBLIC KEY-----\n";
constexpr char kProdKey1[] =
    "-----BEGIN PUBLIC KEY-----\n"
    "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE6fhJGX2sfZcvpewvhKvLh6a4DvU5\n"
    "lOKihrYQEbUFQqu8hT3kgOpLtWq1Mrbctl7lIqfIwHC9obxQKus9CoIElw==\n"
    "-----END PUBLIC KEY-----\n";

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
