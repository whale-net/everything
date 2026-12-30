package configcompose

import (
	"errors"
	"fmt"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	"google.golang.org/protobuf/proto"
)

// ErrNoConfigVersion marks a config that was never assigned a version.
var ErrNoConfigVersion = errors.New("device config has no version")

// EncodeForBoard is the wire encoding of every config published to a board. A
// board rejects version 0 as stale, so it is refused here.
func EncodeForBoard(cfg *configpb.DeviceConfig) ([]byte, error) {
	if cfg.GetVersion() == 0 {
		return nil, ErrNoConfigVersion
	}
	wire, err := proto.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal config wire payload: %w", err)
	}
	return wire, nil
}
