// Host-side unit tests for MQTT broker endpoint precedence:
// explicit NVS key > /v1/token endpoint > compile-time default.

#include "firmware/credentials/broker_config.h"

#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

TEST(BrokerConfig, FallsBackToCompileTimeDefaults) {
  BrokerSources s;
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_STREQ(e.host, defaults::kMqttHost);
  EXPECT_EQ(e.port, defaults::kMqttPort);
  EXPECT_EQ(e.tls, defaults::kMqttTls);
}

TEST(BrokerConfig, TokenEndpointOverridesDefaults) {
  BrokerSources s;
  s.token_has_host = true;
  s.token_host = "broker.token";
  s.token_has_port = true;
  s.token_port = 8883;
  s.token_has_tls = true;
  s.token_tls = true;
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_STREQ(e.host, "broker.token");
  EXPECT_EQ(e.port, 8883);
  EXPECT_TRUE(e.tls);
}

TEST(BrokerConfig, ExplicitNvsHostBeatsToken) {
  BrokerSources s;
  s.nvs_has_host = true;
  s.nvs_host = "broker.nvs";
  s.token_has_host = true;
  s.token_host = "broker.token";
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_STREQ(e.host, "broker.nvs");
}

TEST(BrokerConfig, EmptyNvsHostFallsThroughToToken) {
  BrokerSources s;
  s.nvs_has_host = true;
  s.nvs_host = "";
  s.token_has_host = true;
  s.token_host = "broker.token";
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_STREQ(e.host, "broker.token");
}

TEST(BrokerConfig, ExplicitNvsPortBeatsToken) {
  BrokerSources s;
  s.nvs_has_port = true;
  s.nvs_port = 1883;
  s.token_has_port = true;
  s.token_port = 8883;
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_EQ(e.port, 1883);
}

TEST(BrokerConfig, ZeroNvsPortFallsThroughToToken) {
  BrokerSources s;
  s.nvs_has_port = true;
  s.nvs_port = 0;
  s.token_has_port = true;
  s.token_port = 8883;
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_EQ(e.port, 8883);
}

TEST(BrokerConfig, TokenTlsTrueUpgradesDefault) {
  BrokerSources s;
  s.token_has_tls = true;
  s.token_tls = true;
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_TRUE(e.tls);
}

// Only an explicit NVS mqtt_tls=0 may yield plaintext; a token must never
// downgrade a build that defaults to TLS.
TEST(BrokerConfig, TokenTlsFalseNeverDowngrades) {
  BrokerSources s;
  s.token_has_tls = true;
  s.token_tls = false;
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_EQ(e.tls, defaults::kMqttTls);
}

TEST(BrokerConfig, ExplicitNvsTlsFalseForcesPlaintext) {
  BrokerSources s;
  s.nvs_has_tls = true;
  s.nvs_tls = false;
  s.token_has_tls = true;
  s.token_tls = true;
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_FALSE(e.tls);
}

TEST(BrokerConfig, ExplicitNvsTlsTrueBeatsTokenFalse) {
  BrokerSources s;
  s.nvs_has_tls = true;
  s.nvs_tls = true;
  s.token_has_tls = true;
  s.token_tls = false;
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_TRUE(e.tls);
}

// Clearing the NVS host must revert to the token/default rather than leave
// MQTT disabled.
TEST(BrokerConfig, ClearedNvsHostReversesToFallback) {
  BrokerSources s;
  s.nvs_has_host = false;
  s.nvs_host = "";
  BrokerEndpoint e = ResolveBrokerEndpoint(s);
  EXPECT_STRNE(e.host, "");
  EXPECT_STREQ(e.host, defaults::kMqttHost);
}

}  // namespace
}  // namespace firmware
