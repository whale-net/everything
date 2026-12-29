#pragma once

#include <cstddef>
#include <cstdint>

namespace firmware {

enum class Command { kUnknown, kReset, kFactoryReset, kOtaCheck, kRotateCredential };

// Parses the text payload of a leaflab/<device_id>/command message.
Command ParseCommand(const uint8_t* payload, size_t length);

}  // namespace firmware
