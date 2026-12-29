#include "firmware/credentials/device_api_wire.h"

#include <cstdio>
#include <cstring>

namespace firmware::deviceapi {
namespace {

bool Plain(const char* s) {
  if (s == nullptr || s[0] == '\0') return false;
  for (; *s; ++s) {
    if (*s == '"' || *s == '\\' || static_cast<unsigned char>(*s) < 0x20) {
      return false;
    }
  }
  return true;
}

struct Span {
  const char* p = nullptr;
  size_t n = 0;
};

// Skips one JSON value starting at i; returns the index past it or len on error.
size_t SkipValue(const char* s, size_t i, size_t len) {
  if (i >= len) return len;
  if (s[i] == '"') {
    for (++i; i < len; ++i) {
      if (s[i] == '\\') ++i;
      else if (s[i] == '"') return i + 1;
    }
    return len;
  }
  if (s[i] == '{' || s[i] == '[') {
    int depth = 0;
    for (; i < len; ++i) {
      if (s[i] == '"') {
        i = SkipValue(s, i, len) - 1;
      } else if (s[i] == '{' || s[i] == '[') {
        ++depth;
      } else if (s[i] == '}' || s[i] == ']') {
        if (--depth == 0) return i + 1;
      }
    }
    return len;
  }
  while (i < len && s[i] != ',' && s[i] != '}' && s[i] != ' ' &&
         s[i] != '\n' && s[i] != '\r' && s[i] != '\t') {
    ++i;
  }
  return i;
}

size_t SkipWs(const char* s, size_t i, size_t len) {
  while (i < len && (s[i] == ' ' || s[i] == '\n' || s[i] == '\r' ||
                     s[i] == '\t')) {
    ++i;
  }
  return i;
}

// Finds a top-level key's raw value span.
bool FindKey(const char* s, size_t len, const char* key, Span* out) {
  size_t klen = strlen(key);
  size_t i = SkipWs(s, 0, len);
  if (i >= len || s[i] != '{') return false;
  ++i;
  while (true) {
    i = SkipWs(s, i, len);
    if (i >= len || s[i] == '}') return false;
    if (s[i] == ',') { ++i; continue; }
    if (s[i] != '"') return false;
    size_t kend = SkipValue(s, i, len);
    if (kend >= len) return false;
    bool match = (kend - i - 2 == klen) && memcmp(s + i + 1, key, klen) == 0;
    i = SkipWs(s, kend, len);
    if (i >= len || s[i] != ':') return false;
    i = SkipWs(s, i + 1, len);
    size_t vend = SkipValue(s, i, len);
    if (vend > len || vend == i) return false;
    if (match) {
      out->p = s + i;
      out->n = vend - i;
      return true;
    }
    i = vend;
  }
}

// Copies a string value (no escapes accepted) into dst.
bool GetString(const char* s, size_t len, const char* key, char* dst,
               size_t cap) {
  Span v;
  if (!FindKey(s, len, key, &v)) return false;
  if (v.n < 2 || v.p[0] != '"' || v.p[v.n - 1] != '"') return false;
  size_t n = v.n - 2;
  if (n == 0 || n >= cap || memchr(v.p + 1, '\\', n) != nullptr) return false;
  memcpy(dst, v.p + 1, n);
  dst[n] = '\0';
  return true;
}

}  // namespace

size_t BuildEnrolBody(char* out, size_t cap, const char* device_id,
                      const char* code, const char* credential) {
  if (!Plain(device_id) || !Plain(code) || !Plain(credential)) return 0;
  int n = snprintf(out, cap,
                   "{\"device_id\":\"%s\",\"code\":\"%s\",\"credential\":\"%s\"}",
                   device_id, code, credential);
  return (n > 0 && static_cast<size_t>(n) < cap) ? static_cast<size_t>(n) : 0;
}

size_t BuildTokenBody(char* out, size_t cap, const char* device_id,
                      const char* credential) {
  if (!Plain(device_id) || !Plain(credential)) return 0;
  int n = snprintf(out, cap, "{\"device_id\":\"%s\",\"credential\":\"%s\"}",
                   device_id, credential);
  return (n > 0 && static_cast<size_t>(n) < cap) ? static_cast<size_t>(n) : 0;
}

size_t BuildReplaceBody(char* out, size_t cap, const char* device_id,
                        const char* credential, const char* new_credential) {
  if (!Plain(device_id) || !Plain(credential) || !Plain(new_credential)) return 0;
  int n = snprintf(out, cap,
                   "{\"device_id\":\"%s\",\"credential\":\"%s\","
                   "\"new_credential\":\"%s\"}",
                   device_id, credential, new_credential);
  return (n > 0 && static_cast<size_t>(n) < cap) ? static_cast<size_t>(n) : 0;
}

bool ParseTokenResponse(const char* json, size_t len, TokenResponse* out) {
  *out = TokenResponse();
  if (!GetString(json, len, "username", out->username, sizeof(out->username)) ||
      !GetString(json, len, "password", out->password, sizeof(out->password))) {
    return false;
  }
  // client_id is optional on the wire; the board falls back to username.
  if (!GetString(json, len, "client_id", out->client_id,
                 sizeof(out->client_id))) {
    snprintf(out->client_id, sizeof(out->client_id), "%s", out->username);
  }
  Span exp;
  if (!FindKey(json, len, "expires_at", &exp) || exp.n == 0 || exp.n > 19) {
    return false;
  }
  int64_t v = 0;
  for (size_t i = 0; i < exp.n; ++i) {
    if (exp.p[i] < '0' || exp.p[i] > '9') return false;
    v = v * 10 + (exp.p[i] - '0');
  }
  out->expires_at = v;
  Span offer;
  if (FindKey(json, len, "offer", &offer) && offer.p[0] == '{') {
    // An oversized offer is dropped; it must not cost the board its login.
    if (offer.n < sizeof(out->offer)) {
      memcpy(out->offer, offer.p, offer.n);
      out->offer[offer.n] = '\0';
      out->has_offer = true;
    }
  }
  return true;
}

}  // namespace firmware::deviceapi
