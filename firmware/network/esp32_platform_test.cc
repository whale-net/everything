// esp32_platform.cc against fake Arduino headers (fakes/).

#include "firmware/network/esp32_platform.h"

#include <cstddef>

#include "PubSubClient.h"
#include "pw_unit_test/framework.h"

extern bool MQTTConnect(const char* host, uint16_t port, const char* id,
                        const char* user, const char* pass,
                        const char* lwt_topic, const char* lwt_payload,
                        bool tls);

namespace {

int g_received = 0;
void Count(const char*, const uint8_t*, size_t) { ++g_received; }

// Delivers one message on whichever client is connected.
void DeliverToConnected() {
  char topic[] = "leaflab/dev/command";
  byte payload[] = "ota_check";
  for (PubSubClient* c : PubSubClient::All()) {
    if (c->connected()) c->Deliver(topic, payload, sizeof(payload) - 1);
  }
}

// The callback is registered before the first connect, as at boot.
void ExpectDelivery(bool tls) {
  MQTTSetCallback(&Count);
  g_received = 0;
  ASSERT_TRUE(MQTTConnect("broker", 1, "id", "u", "p", "lwt", "offline", tls));
  DeliverToConnected();
  EXPECT_EQ(g_received, 1);
  MQTTDisconnect();
}

TEST(Esp32Platform, TlsSessionDeliversMessages) { ExpectDelivery(true); }

TEST(Esp32Platform, PlainSessionDeliversMessages) { ExpectDelivery(false); }

}  // namespace
