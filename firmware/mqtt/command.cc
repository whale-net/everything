#include "firmware/mqtt/command.h"

#include <cstring>

namespace firmware {

Command ParseCommand(const uint8_t* payload, size_t length) {
  char cmd[32] = {};
  size_t n = length < sizeof(cmd) - 1 ? length : sizeof(cmd) - 1;
  if (payload != nullptr) memcpy(cmd, payload, n);
  if (strcmp(cmd, "factory_reset") == 0) return Command::kFactoryReset;
  if (strcmp(cmd, "reset") == 0) return Command::kReset;
  if (strcmp(cmd, "ota_check") == 0) return Command::kOtaCheck;
  if (strcmp(cmd, "rotate_credential") == 0) return Command::kRotateCredential;
  return Command::kUnknown;
}

}  // namespace firmware
