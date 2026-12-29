// Writes the production signing keys (slots below kDevKeySlot) to stdout, each
// followed by a NUL, so host binaries embed exactly what firmware compiles in.
#include <cstddef>
#include <cstdio>

#include "firmware/network/signing_keys.h"

int main() {
  for (size_t slot = 0; slot < firmware::network::kDevKeySlot; ++slot) {
    std::fputs(firmware::network::SigningKey(slot), stdout);
    std::fputc('\0', stdout);
  }
  return std::ferror(stdout) != 0 || std::fflush(stdout) != 0;
}
