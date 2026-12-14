#pragma once

// IUpdateState over ESP32 NVS.
//   namespace "identity": ar_mark    (decimal string; identity partition)
//   namespace "update":   dev_ota ("1"/"0"), last_result (0-4), last_reason

#include "firmware/mqtt/update_state.h"

namespace firmware {

class NvsUpdateState final : public IUpdateState {
 public:
  UpdateStateSnapshot Load() override;
};

}  // namespace firmware
