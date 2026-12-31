package repository

import "time"

// FirmwareFlashPart is one immutable part of a firmware artifact's USB flash
// set: Size bytes written at Offset on the board's flash. Name is one of
// FirmwareFlashPartNames; SHA256 is the part's own bare lowercase hex digest
// and StorageKey its CAS object key.
type FirmwareFlashPart struct {
	ArtifactID string
	Name       string
	Offset     int64
	Size       int64
	SHA256     string
	StorageKey string
	CreatedAt  time.Time
}

// FirmwareFlashPartNames lists every part a complete flash set carries.
var FirmwareFlashPartNames = []string{"bootloader", "partitions", "otadata", "app"}
