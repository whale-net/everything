#pragma once

#include "WiFi.h"

class WiFiClientSecure : public WiFiClient {
 public:
  void stop() {}
  void setCACert(const char*) {}
};
