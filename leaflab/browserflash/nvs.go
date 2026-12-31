package browserflash

import "errors"

// Default NVS partition geometry from partitions_ota_4MB.csv.
const (
	NVSPartitionOffset = 0x9000
	NVSPartitionSize   = 0x5000
	NVSPageSize        = 4096
	NVSEntrySize       = 32
	NVSMaxEntries      = 126
)

// ErrNotImplemented marks scaffold stubs pending the implementation phase.
var ErrNotImplemented = errors.New("browserflash: not implemented")

// Changes maps a named setting to its new value. A nil value clears the key;
// a key absent from the map is left unchanged.
type Changes map[string]*string

// Board reports what ParseBoard found in the board's default NVS partition
// (0x9000/0x5000) and identity partition (0x3D0000/0x20000).
type Board struct {
	HasIdentity          bool
	HasCredential        bool
	HasPendingCredential bool
	HasStoredWifi        bool
	HasStickerPassword   bool
	HasAntiRollbackMark  bool

	// StickerPassword is read from the identity partition for display only and
	// must never be logged or sent to LeafLab.
	StickerPassword string
	AntiRollbackMark uint32
}

// ParseBoard inspects the default NVS partition and the identity partition.
// HasIdentity is true when either partition carries LeafLab identity records.
func ParseBoard(nvs, identityPartition []byte) (Board, error) {
	return Board{}, ErrNotImplemented
}

// ApplySettings returns a new default NVS partition image with only the named
// keys set or cleared. Existing identity records and unrelated namespaces are
// preserved, and a power loss at any point of writing the returned image
// leaves the credential and anti-rollback mark readable.
func ApplySettings(nvs []byte, changes Changes) ([]byte, error) {
	return nil, ErrNotImplemented
}
