#include "firmware/credentials/esp32_device_io.h"

#include <Preferences.h>
#include <WiFiClientSecure.h>
#include <esp_random.h>
#include <time.h>

#include "firmware/network/tls_gate.h"
#include "firmware/network/trust_anchors.h"
#include "pw_log/log.h"

namespace firmware {
namespace {
bool ReadKey(const char* ns, const char* key, char* out, size_t cap) {
  Preferences p;
  if (!p.begin(ns, /*readOnly=*/true)) return false;
  size_t n = p.getString(key, out, cap);
  p.end();
  return n > 0;
}
}  // namespace

bool NvsIdentityStore::LoadCredential(char* out, size_t cap) {
  return ReadKey("identity", "credential", out, cap);
}

bool NvsIdentityStore::SaveCredential(const char* credential) {
  Preferences p;
  if (!p.begin("identity", /*readOnly=*/false)) return false;
  bool ok = p.putString("credential", credential) > 0;
  p.end();
  return ok;
}

bool NvsIdentityStore::LoadEnrolCode(char* out, size_t cap) {
  return ReadKey("creds", "enrol_code", out, cap);
}

bool NvsIdentityStore::EraseEnrolCode() {
  Preferences p;
  if (!p.begin("creds", /*readOnly=*/false)) return false;
  bool ok = p.remove("enrol_code");
  p.end();
  return ok;
}

bool NvsIdentityStore::LoadPendingCredential(char* out, size_t cap) {
  return ReadKey("identity", "pending_cred", out, cap);
}

bool NvsIdentityStore::SavePendingCredential(const char* credential) {
  Preferences p;
  if (!p.begin("identity", /*readOnly=*/false)) return false;
  bool ok = p.putString("pending_cred", credential) > 0;
  p.end();
  return ok;
}

bool NvsIdentityStore::ErasePendingCredential() {
  Preferences p;
  if (!p.begin("identity", /*readOnly=*/false)) return false;
  bool ok = !p.isKey("pending_cred") || p.remove("pending_cred");
  p.end();
  return ok;
}

int HttpsDeviceApiClient::PostJson(const char* path, const char* body,
                                   char* resp, size_t resp_cap) {
  static char roots[4096];
  resp[0] = '\0';
  // TLS needs a set clock; callers gate on SNTP before reaching here.
  if (time(nullptr) < firmware::network::kMinValidEpochSec) return -1;
  if (firmware::network::ConcatenatedTrustAnchors(roots, sizeof(roots)) == 0) {
    return -1;
  }
  WiFiClientSecure client;
  client.setCACert(roots);
  client.setTimeout(10000);  // milliseconds
  if (!client.connect(host_, 443)) return -1;
  size_t blen = strlen(body);
  client.printf(
      "POST %s HTTP/1.0\r\nHost: %s\r\nContent-Type: application/json\r\n"
      "Content-Length: %u\r\nConnection: close\r\n\r\n",
      path, host_, static_cast<unsigned>(blen));
  client.write(reinterpret_cast<const uint8_t*>(body), blen);

  // Status line: "HTTP/1.x NNN ...".
  String line = client.readStringUntil('\n');
  int status = line.length() > 12 ? line.substring(9, 12).toInt() : -1;
  while (client.connected() || client.available()) {
    line = client.readStringUntil('\n');
    if (line == "\r" || line.length() == 0) break;  // end of headers
  }
  size_t n = 0;
  while ((client.connected() || client.available()) && n + 1 < resp_cap) {
    int c = client.read();
    if (c < 0) {
      if (!client.connected()) break;
      continue;
    }
    resp[n++] = static_cast<char>(c);
  }
  resp[n] = '\0';
  client.stop();
  return status;
}

void HardwareEntropy::Fill(uint8_t* out, size_t len) {
  esp_fill_random(out, len);
}

}  // namespace firmware
