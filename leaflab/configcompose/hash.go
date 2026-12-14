package configcompose

import (
	"crypto/sha256"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	"google.golang.org/protobuf/proto"
)

// ConfigHash is the SHA-256 of cfg's deterministic wire encoding -- the value
// a board reports as FirmwareReport.config_hash and the server compares
// against its last accepted config. A nil config hashes to nil ("none").
func ConfigHash(cfg *configpb.DeviceConfig) []byte {
	if cfg == nil {
		return nil
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(cfg)
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(b)
	return sum[:]
}
