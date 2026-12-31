package browserflash

import (
	"crypto/rand"
	"fmt"
)

// Identity partition geometry from flash_config.bzl (ESP32_OTA_4MB_DIO_80M).
const (
	IdentityPartitionOffset = 0x3D0000
	IdentityPartitionSize   = 0x20000
)

const (
	identityAlphabet   = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	identityPasswordLn = 10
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

func randomStickerPassword() (string, error) {
	out := make([]byte, identityPasswordLn)
	const n = byte(len(identityAlphabet))
	// Rejection sampling keeps the distribution uniform.
	limit := byte(256 - (256 % int(n)))
	var buf [identityPasswordLn]byte
	for i := 0; i < len(out); {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		for _, b := range buf {
			if b >= limit {
				continue
			}
			out[i] = identityAlphabet[int(b)%int(n)]
			i++
			if i == len(out) {
				break
			}
		}
	}
	return string(out), nil
}

func makeIdentityImage(stickerPassword string, rollbackMark uint32) ([]byte, error) {
	namespaces := map[int]string{1: "identity"}
	rec1, err := strEntries(1, "sticker_pw", stickerPassword)
	if err != nil {
		return nil, err
	}
	rec2, err := strEntries(1, "ar_mark", fmt.Sprintf("%d", rollbackMark))
	if err != nil {
		return nil, err
	}
	records := []nvsRecord{
		{ns: 1, key: "sticker_pw", entries: rec1},
		{ns: 1, key: "ar_mark", entries: rec2},
	}
	part, err := buildNVS(namespaces, records)
	if err != nil {
		return nil, err
	}
	img := make([]byte, IdentityPartitionSize)
	for i := range img {
		img[i] = 0xFF
	}
	copy(img, part)
	return img, nil
}

// NewIdentityImage generates an identity partition image with a new random
// sticker password in namespace "identity" together with ar_mark.
func NewIdentityImage() (IdentityImage, error) {
	pw, err := randomStickerPassword()
	if err != nil {
		return IdentityImage{}, err
	}
	img, err := makeIdentityImage(pw, 0)
	if err != nil {
		return IdentityImage{}, err
	}
	return IdentityImage{
		Image:            img,
		StickerPassword:  pw,
		AntiRollbackMark: 0,
	}, nil
}
