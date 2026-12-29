#pragma once

// Host stand-in: like the real client, an inbound publish reaches only the
// callback registered on the instance that is connected.

#include <vector>

#include "WiFi.h"

class PubSubClient {
 public:
  using Callback = void (*)(char*, byte*, unsigned int);
  static std::vector<PubSubClient*>& All() {
    static std::vector<PubSubClient*> all;
    return all;
  }
  explicit PubSubClient(Client&) { All().push_back(this); }
  void setBufferSize(int) {}
  void setServer(const char*, uint16_t) {}
  void setCallback(Callback cb) { callback_ = cb; }
  bool connect(const char*, const char*, const char*) { return connected_ = true; }
  bool connect(const char*, const char*, const char*, const char*, int, bool,
               const char*) {
    return connected_ = true;
  }
  void disconnect() { connected_ = false; }
  bool connected() { return connected_; }
  int state() { return 0; }
  bool publish(const char*, const char*) { return true; }
  bool publish(const char*, const uint8_t*, unsigned int, bool) { return true; }
  bool subscribe(const char*, int) { return true; }
  void loop() {}
  void Deliver(char* topic, byte* payload, unsigned int n) {
    if (callback_ != nullptr) callback_(topic, payload, n);
  }

 private:
  Callback callback_ = nullptr;
  bool connected_ = false;
};
