package browserflash

import (
	"fmt"
	"strconv"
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

// ParseMAC parses a 6-group colon-separated MAC address as esptool reports it.
func ParseMAC(mac string) ([]byte, error) {
	groups := strings.Split(strings.TrimSpace(mac), ":")
	if len(groups) != 6 {
		return nil, fmt.Errorf("browserflash: MAC %q must have 6 groups", mac)
	}
	out := make([]byte, 6)
	for i, group := range groups {
		if len(group) != 2 {
			return nil, fmt.Errorf("browserflash: MAC group %q must be 2 hex digits", group)
		}
		v, err := strconv.ParseUint(group, 16, 8)
		if err != nil {
			return nil, fmt.Errorf("browserflash: MAC group %q is not hex", group)
		}
		out[i] = byte(v)
	}
	return out, nil
}

// DeviceIDFromMACString turns a colon-separated MAC into the board's
// "leaflab-xxxxxxxxxxxx" device identifier.
func DeviceIDFromMACString(mac string) (string, error) {
	b, err := ParseMAC(mac)
	if err != nil {
		return "", err
	}
	return DeviceID(b)
}
