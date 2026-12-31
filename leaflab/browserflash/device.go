package browserflash

// DeviceID formats a 6-byte ESP32 base MAC as the sensorboard's device
// identifier, "leaflab-xxxxxxxxxxxx".
func DeviceID(mac []byte) (string, error) {
	return "", ErrNotImplemented
}
