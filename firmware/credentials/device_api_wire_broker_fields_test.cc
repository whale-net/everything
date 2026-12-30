// Parsing of the optional broker endpoint fields on POST /v1/token.

#include "firmware/credentials/device_api_wire.h"

#include <cstring>

#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

constexpr char kBaseToken[] =
    "{\"username\":\"d\",\"password\":\"J\",\"expires_at\":1800000100";

bool ParseBrokerJson(const char* extra, deviceapi::TokenResponse* out) {
  static char json[2048];
  snprintf(json, sizeof(json), "%s%s}", kBaseToken, extra);
  return deviceapi::ParseTokenResponse(json, strlen(json), out);
}

TEST(BrokerWire, AbsentBrokerFieldsLeaveFlagsUnset) {
  deviceapi::TokenResponse r;
  ASSERT_TRUE(ParseBrokerJson("", &r));
  EXPECT_FALSE(r.has_mqtt_host);
  EXPECT_FALSE(r.has_mqtt_port);
  EXPECT_FALSE(r.has_mqtt_tls);
}

TEST(BrokerWire, ParsesHostPortAndTls) {
  deviceapi::TokenResponse r;
  ASSERT_TRUE(ParseBrokerJson(
      ",\"mqtt_host\":\"broker.example\",\"mqtt_port\":8883,\"mqtt_tls\":true",
      &r));
  EXPECT_TRUE(r.has_mqtt_host);
  EXPECT_STREQ(r.mqtt_host, "broker.example");
  EXPECT_TRUE(r.has_mqtt_port);
  EXPECT_EQ(r.mqtt_port, 8883);
  EXPECT_TRUE(r.has_mqtt_tls);
  EXPECT_TRUE(r.mqtt_tls);
}

TEST(BrokerWire, RecordsExplicitTlsFalse) {
  deviceapi::TokenResponse r;
  ASSERT_TRUE(ParseBrokerJson(",\"mqtt_tls\":false", &r));
  EXPECT_TRUE(r.has_mqtt_tls);
  EXPECT_FALSE(r.mqtt_tls);
}

TEST(BrokerWire, AcceptsHighestPortAndRejectsZero) {
  deviceapi::TokenResponse r;
  ASSERT_TRUE(ParseBrokerJson(",\"mqtt_port\":65535", &r));
  EXPECT_TRUE(r.has_mqtt_port);
  EXPECT_EQ(r.mqtt_port, 65535);
  ASSERT_TRUE(ParseBrokerJson(",\"mqtt_port\":0", &r));
  EXPECT_FALSE(r.has_mqtt_port);
}

TEST(BrokerWire, RejectsOutOfRangeAndNonNumericPort) {
  deviceapi::TokenResponse r;
  ASSERT_TRUE(ParseBrokerJson(",\"mqtt_port\":70000", &r));
  EXPECT_FALSE(r.has_mqtt_port);
  ASSERT_TRUE(ParseBrokerJson(",\"mqtt_port\":\"8883\"", &r));
  EXPECT_FALSE(r.has_mqtt_port);
  ASSERT_TRUE(ParseBrokerJson(",\"mqtt_port\":8883.5", &r));
  EXPECT_FALSE(r.has_mqtt_port);
}

TEST(BrokerWire, IgnoresMalformedTls) {
  deviceapi::TokenResponse r;
  ASSERT_TRUE(ParseBrokerJson(",\"mqtt_tls\":\"true\"", &r));
  EXPECT_FALSE(r.has_mqtt_tls);
}

TEST(BrokerWire, DropsOversizedHost) {
  deviceapi::TokenResponse r;
  static char extra[256];
  char host[80];
  memset(host, 'h', sizeof(host) - 1);
  host[sizeof(host) - 1] = '\0';
  snprintf(extra, sizeof(extra), ",\"mqtt_host\":\"%s\"", host);
  ASSERT_TRUE(ParseBrokerJson(extra, &r));
  EXPECT_FALSE(r.has_mqtt_host);
}

TEST(BrokerWire, MalformedBrokerFieldsDoNotFailLogin) {
  deviceapi::TokenResponse r;
  ASSERT_TRUE(ParseBrokerJson(
      ",\"mqtt_host\":42,\"mqtt_port\":-1,\"mqtt_tls\":null", &r));
  EXPECT_FALSE(r.has_mqtt_host);
  EXPECT_FALSE(r.has_mqtt_port);
  EXPECT_FALSE(r.has_mqtt_tls);
  EXPECT_STREQ(r.username, "d");
}

}  // namespace
}  // namespace firmware
