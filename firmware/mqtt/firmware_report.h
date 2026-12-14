#pragma once

// Builds the connect-time FirmwareReport (host-safe; no Arduino deps).

#include <cstddef>
#include <cstdint>

#include "firmware/proto/firmware.pb.h"

namespace firmware {

struct ReportInputs {
  uint64_t running_build = 0;
  const char* hardware_target = "";
  const char* trust_anchor_marker = "";
  uint64_t anti_rollback_mark = 0;
  bool dev_ota = false;
  firmware_UpdateResult last_update_result = firmware_UpdateResult_UPDATE_RESULT_NONE;
  const char* update_reason = "";
  const uint8_t* config_hash = nullptr;  // 32 bytes, or null for "none".
  const char* mqtt_username = "";
};

// Serialises the report into buf, setting *len. False on overflow.
bool EncodeFirmwareReport(const ReportInputs& in, uint8_t* buf, size_t cap,
                          size_t* len);

}  // namespace firmware
