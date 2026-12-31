package browserflash

import (
	"fmt"
	"strings"
)

// DeviceID formats a 6-byte ESP32 base MAC as the sensorboard's device
// identifier, "leaflab-xxxxxxxxxxxx".
func DeviceID(mac []byte) (string, error) {
	if len(mac) != 6 {
		return "", fmt.Errorf("browserflash: MAC must be 6 bytes, got %d", len(mac))
	}
	var b strings.Builder
	b.WriteString("leaflab-")
	const hexDigits = "0123456789abcdef"
	for _, c := range mac {
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&0x0F])
	}
	return b.String(), nil
}
