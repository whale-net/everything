#pragma once

// Host stand-in for the Arduino core pieces esp32_platform.cc uses.

#include <cstddef>
#include <cstdint>
#include <string>

using byte = uint8_t;
inline uint32_t millis() { return 0; }
inline void configTime(long, int, const char*, const char*) {}

class Client {};
class WiFiClient : public Client {};

constexpr int WL_CONNECTED = 3;
constexpr int WIFI_STA = 1;

struct FakeIp {
  std::string toString() const { return "0.0.0.0"; }
};

struct FakeWiFi {
  void mode(int) {}
  void setAutoReconnect(bool) {}
  void begin(const char*, const char*) {}
  int status() { return WL_CONNECTED; }
  FakeIp localIP() { return {}; }
};
inline FakeWiFi WiFi;
