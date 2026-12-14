#include "firmware/mqtt/firmware_report.h"

#include <cstring>

#include "pb_decode.h"
#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

TEST(FirmwareReport, RoundTripsAllFields) {
  uint8_t hash[32];
  for (int i = 0; i < 32; ++i) hash[i] = static_cast<uint8_t>(i);
  ReportInputs in;
  in.running_build = 42;
  in.hardware_target = "esp32-elegoo";
  in.trust_anchor_marker = "0123456789abcdef01234567";
  in.anti_rollback_mark = 40;
  in.dev_ota = true;
  in.last_update_result = firmware_UpdateResult_UPDATE_RESULT_ROLLED_BACK;
  in.update_reason = "no_reconnect";
  in.config_hash = hash;
  in.mqtt_username = "board-1";

  uint8_t buf[firmware_FirmwareReport_size];
  size_t n = 0;
  ASSERT_TRUE(EncodeFirmwareReport(in, buf, sizeof(buf), &n));

  firmware_FirmwareReport r = firmware_FirmwareReport_init_zero;
  pb_istream_t s = pb_istream_from_buffer(buf, n);
  ASSERT_TRUE(pb_decode(&s, firmware_FirmwareReport_fields, &r));
  EXPECT_EQ(r.running_build, 42u);
  EXPECT_STREQ(r.hardware_target, "esp32-elegoo");
  EXPECT_STREQ(r.trust_anchor_marker, "0123456789abcdef01234567");
  EXPECT_EQ(r.anti_rollback_mark, 40u);
  EXPECT_TRUE(r.dev_ota);
  EXPECT_EQ(r.last_update_result, firmware_UpdateResult_UPDATE_RESULT_ROLLED_BACK);
  EXPECT_STREQ(r.update_reason, "no_reconnect");
  ASSERT_EQ(r.config_hash.size, 32u);
  EXPECT_EQ(std::memcmp(r.config_hash.bytes, hash, 32), 0);
  EXPECT_STREQ(r.mqtt_username, "board-1");
}

TEST(FirmwareReport, NoConfigHashMeansNone) {
  ReportInputs in;
  uint8_t buf[firmware_FirmwareReport_size];
  size_t n = 0;
  ASSERT_TRUE(EncodeFirmwareReport(in, buf, sizeof(buf), &n));
  firmware_FirmwareReport r = firmware_FirmwareReport_init_zero;
  pb_istream_t s = pb_istream_from_buffer(buf, n);
  ASSERT_TRUE(pb_decode(&s, firmware_FirmwareReport_fields, &r));
  EXPECT_EQ(r.config_hash.size, 0u);
}

}  // namespace
}  // namespace firmware
