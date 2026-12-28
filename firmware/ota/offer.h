#pragma once

// Parses the `offer` object from a credential-exchange response:
// {"build":N,"sha256":"..","size":N,"url":"..","url_expires_at":N}.
// The URL is secret; callers must never log it.

#include <cstddef>
#include <cstdint>

namespace firmware::ota {

struct ParsedOffer {
  uint32_t build = 0;
  uint32_t size = 0;
  // Presigned S3 links run to about 450 bytes.
  char url[1024] = {};
};

// False if build/size/url are missing, non-positive, or the url does not fit.
bool ParseOffer(const char* json, ParsedOffer* out);

}  // namespace firmware::ota
