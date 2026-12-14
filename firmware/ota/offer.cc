#include "firmware/ota/offer.h"

#include <cstdlib>
#include <cstring>

namespace firmware::ota {
namespace {

// Returns the position just after `"key":` or nullptr.
const char* FindKey(const char* json, const char* key) {
  char pat[24];
  size_t n = std::strlen(key);
  if (n + 4 > sizeof(pat)) return nullptr;
  pat[0] = '"';
  std::memcpy(pat + 1, key, n);
  pat[n + 1] = '"';
  pat[n + 2] = ':';
  pat[n + 3] = '\0';
  const char* p = std::strstr(json, pat);
  return p ? p + n + 3 : nullptr;
}

bool ReadUint(const char* json, const char* key, uint32_t* out) {
  const char* p = FindKey(json, key);
  if (!p || *p < '0' || *p > '9') return false;
  char* end = nullptr;
  unsigned long long v = std::strtoull(p, &end, 10);
  if (v == 0 || v > 0xffffffffull) return false;
  *out = static_cast<uint32_t>(v);
  return true;
}

int Hex(char c) {
  if (c >= '0' && c <= '9') return c - '0';
  if (c >= 'a' && c <= 'f') return c - 'a' + 10;
  if (c >= 'A' && c <= 'F') return c - 'A' + 10;
  return -1;
}

bool ReadString(const char* json, const char* key, char* out, size_t cap) {
  const char* p = FindKey(json, key);
  if (!p || *p != '"') return false;
  ++p;
  size_t n = 0;
  while (*p && *p != '"') {
    char c = *p++;
    if (c == '\\') {
      char e = *p++;
      if (e == 'u') {
        int v = 0;
        for (int i = 0; i < 4; ++i) {
          int h = Hex(p[i]);
          if (h < 0) return false;
          v = v * 16 + h;
        }
        p += 4;
        if (v > 0x7f) return false;  // URLs are ASCII
        c = static_cast<char>(v);
      } else if (e == '/' || e == '\\' || e == '"') {
        c = e;
      } else {
        return false;
      }
    }
    if (n + 1 >= cap) return false;
    out[n++] = c;
  }
  if (*p != '"' || n == 0) return false;
  out[n] = '\0';
  return true;
}

}  // namespace

bool ParseOffer(const char* json, ParsedOffer* out) {
  ParsedOffer o;
  if (!ReadUint(json, "build", &o.build) || !ReadUint(json, "size", &o.size) ||
      !ReadString(json, "url", o.url, sizeof(o.url))) {
    return false;
  }
  *out = o;
  return true;
}

}  // namespace firmware::ota
