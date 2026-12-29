package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
)

// firmwareProdKeysBlob is generated from firmware/network/signing_keys.cc: one
// NUL-terminated PEM per production slot, empty for an unprovisioned slot.
//
//go:embed firmware_prod_keys.bin
var firmwareProdKeysBlob []byte

// Signed image layout; see firmware/ota/envelope.h.
const (
	envelopeHeaderSize = 160
	envelopeSignedLen  = 80
	envelopeMaxSigLen  = 72
	envelopeProd       = 0
)

// prodImage is what a verified production image's signed header states.
type prodImage struct {
	KeySlot        int32
	BuildNumber    int64
	HardwareTarget string
	Payload        []byte
	PayloadSHA256  [sha256.Size]byte
}

// parseProdKeys returns the keys indexed by slot, nil where unprovisioned.
func parseProdKeys(blob []byte) ([]*ecdsa.PublicKey, error) {
	entries := bytes.Split(bytes.TrimSuffix(blob, []byte{0}), []byte{0})
	keys := make([]*ecdsa.PublicKey, len(entries))
	provisioned := 0
	for slot, entry := range entries {
		if len(entry) == 0 {
			continue
		}
		block, _ := pem.Decode(entry)
		if block == nil {
			return nil, fmt.Errorf("signing key slot %d is not PEM", slot)
		}
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("signing key slot %d: %w", slot, err)
		}
		key, ok := parsed.(*ecdsa.PublicKey)
		if !ok || key.Curve != elliptic.P256() {
			return nil, fmt.Errorf("signing key slot %d is not ECDSA P-256", slot)
		}
		keys[slot] = key
		provisioned++
	}
	if provisioned == 0 {
		return nil, errors.New("no production signing key is compiled in")
	}
	return keys, nil
}

// verifyProdImage checks a signed image against the production keys. Nothing in
// the header is returned unless its signature verifies.
func verifyProdImage(image []byte, keys []*ecdsa.PublicKey) (prodImage, error) {
	if len(image) <= envelopeHeaderSize {
		return prodImage{}, errors.New("image is shorter than its signed header")
	}
	hdr := image[:envelopeHeaderSize]
	if string(hdr[:4]) != "LOTA" || hdr[4] != 1 || hdr[6] != 0 || hdr[7] != 0 {
		return prodImage{}, errors.New("image header is not a version 1 signed envelope")
	}
	sigLen := int(hdr[envelopeSignedLen])
	if sigLen == 0 || sigLen > envelopeMaxSigLen {
		return prodImage{}, errors.New("image signature length is invalid")
	}
	sig := hdr[envelopeSignedLen+1 : envelopeSignedLen+1+sigLen]
	digest := sha256.Sum256(hdr[:envelopeSignedLen])
	slot := -1
	for i, key := range keys {
		if key != nil && ecdsa.VerifyASN1(key, digest[:], sig) {
			slot = i
			break
		}
	}
	if slot < 0 {
		return prodImage{}, errors.New("image signature does not verify against a production signing key")
	}
	if hdr[5] != envelopeProd {
		return prodImage{}, errors.New("image is not on the prod channel")
	}
	target, _, _ := bytes.Cut(hdr[48:envelopeSignedLen], []byte{0})
	out := prodImage{
		KeySlot:        int32(slot),
		BuildNumber:    int64(binary.LittleEndian.Uint32(hdr[8:12])),
		HardwareTarget: string(target),
		Payload:        image[envelopeHeaderSize:],
	}
	copy(out.PayloadSHA256[:], hdr[16:48])
	if int64(binary.LittleEndian.Uint32(hdr[12:16])) != int64(len(out.Payload)) {
		return prodImage{}, errors.New("payload size does not match the signed header")
	}
	if sha256.Sum256(out.Payload) != out.PayloadSHA256 {
		return prodImage{}, errors.New("payload digest does not match the signed header")
	}
	return out, nil
}
