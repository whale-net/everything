#pragma once

#include <cstddef>

namespace firmware {

// Reads the sticker password from the identity partition, where the flash tools
// write it (namespace "identity", key "sticker_pw"). False if the board has none.
bool LoadStickerPassword(char* out, size_t cap);

}  // namespace firmware
