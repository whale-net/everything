package browserflash

// Identity partition geometry from flash_config.bzl (ESP32_OTA_4MB_DIO_80M).
const (
	IdentityPartitionOffset = 0x3D0000
	IdentityPartitionSize   = 0x20000
)

// IdentityImage is a freshly generated identity partition together with the
// sticker password written into it.
type IdentityImage struct {
	// Image is the full 0x20000-byte identity partition.
	Image []byte
	// StickerPassword is 10 characters from A-Z0-9, shown once to the user and
	// never logged or sent to LeafLab.
	StickerPassword string
	// AntiRollbackMark is the initial anti-rollback mark (0 for a new board).
	AntiRollbackMark uint32
}

// NewIdentityImage generates an identity partition image with a new random
// sticker password in namespace "identity" together with ar_mark.
func NewIdentityImage() (IdentityImage, error) {
	return IdentityImage{}, ErrNotImplemented
}
