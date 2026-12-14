#include "firmware/mqtt/firmware_report.h"

#include <cstring>

#include "pb_encode.h"

namespace firmware {

bool EncodeFirmwareReport(const ReportInputs& in, uint8_t* buf, size_t cap,
                          size_t* len) {
  firmware_FirmwareReport r = firmware_FirmwareReport_init_zero;
  r.running_build = in.running_build;
  std::strncpy(r.hardware_target, in.hardware_target, sizeof(r.hardware_target) - 1);
  std::strncpy(r.trust_anchor_marker, in.trust_anchor_marker,
               sizeof(r.trust_anchor_marker) - 1);
  r.anti_rollback_mark = in.anti_rollback_mark;
  r.dev_ota = in.dev_ota;
  r.last_update_result = in.last_update_result;
  std::strncpy(r.update_reason, in.update_reason, sizeof(r.update_reason) - 1);
  if (in.config_hash != nullptr) {
    r.config_hash.size = sizeof(r.config_hash.bytes);
    std::memcpy(r.config_hash.bytes, in.config_hash, r.config_hash.size);
  }
  std::strncpy(r.mqtt_username, in.mqtt_username, sizeof(r.mqtt_username) - 1);

  pb_ostream_t s = pb_ostream_from_buffer(buf, cap);
  if (!pb_encode(&s, firmware_FirmwareReport_fields, &r)) return false;
  *len = s.bytes_written;
  return true;
}

}  // namespace firmware
