#pragma once

// Persisted OTA state the firmware report needs; survives reboot.

#include "firmware/proto/firmware.pb.h"

namespace firmware {

struct UpdateStateSnapshot {
  uint64_t anti_rollback_mark = 0;
  bool dev_ota = false;
  firmware_UpdateResult last_result = firmware_UpdateResult_UPDATE_RESULT_NONE;
  char reason[64] = {};
};

class IUpdateState {
 public:
  virtual ~IUpdateState() = default;
  virtual UpdateStateSnapshot Load() = 0;
};

}  // namespace firmware
