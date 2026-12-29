#include "firmware/mqtt/command.h"

#include <cstring>

#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

Command Parse(const char* s) {
  return ParseCommand(reinterpret_cast<const uint8_t*>(s), strlen(s));
}

TEST(Command, ParsesKnownCommands) {
  EXPECT_EQ(Parse("reset"), Command::kReset);
  EXPECT_EQ(Parse("factory_reset"), Command::kFactoryReset);
  EXPECT_EQ(Parse("ota_check"), Command::kOtaCheck);
  EXPECT_EQ(Parse("rotate_credential"), Command::kRotateCredential);
}

TEST(Command, RejectsUnknownAndTruncated) {
  EXPECT_EQ(Parse("ota_chec"), Command::kUnknown);
  EXPECT_EQ(Parse("ota_check "), Command::kUnknown);
  EXPECT_EQ(Parse(""), Command::kUnknown);
  EXPECT_EQ(ParseCommand(nullptr, 0), Command::kUnknown);
}

}  // namespace
}  // namespace firmware
