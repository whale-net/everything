#include "firmware/mqtt/nvs_update_state.h"

#include <Preferences.h>

#include <cstdlib>
#include <cstring>

namespace firmware {

UpdateStateSnapshot NvsUpdateState::Load() {
  UpdateStateSnapshot s;
  Preferences id;
  if (id.begin("identity", /*readOnly=*/true)) {
    s.anti_rollback_mark = std::strtoull(id.getString("ar_mark", "0").c_str(), nullptr, 10);
    id.end();
  }
  Preferences up;
  if (up.begin("update", /*readOnly=*/true)) {
    s.dev_ota = up.getString("dev_ota", "0") == "1";
    long r = up.getString("last_result", "0").toInt();
    if (r >= firmware_UpdateResult_UPDATE_RESULT_NONE &&
        r <= firmware_UpdateResult_UPDATE_RESULT_ROLLED_BACK) {
      s.last_result = static_cast<firmware_UpdateResult>(r);
    }
    std::strncpy(s.reason, up.getString("last_reason", "").c_str(), sizeof(s.reason) - 1);
    up.end();
  }
  return s;
}

}  // namespace firmware
