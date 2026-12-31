#include "firmware/portal/sticker_password.h"

#include <Preferences.h>

namespace firmware {

bool LoadStickerPassword(char* out, size_t cap) {
    if (cap == 0) return false;
    out[0] = '\0';
    Preferences p;
    // The partition label matters: without it this would open the default NVS.
    if (!p.begin("identity", /*readOnly=*/true, "identity")) return false;
    size_t n = p.getString("sticker_pw", out, cap);
    p.end();
    return n > 0;
}

}  // namespace firmware
