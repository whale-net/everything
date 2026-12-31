package browserflash

// Mode selects how the board is flashed.
type Mode string

const (
	// ModeNewBoard writes a new identity before the flash set and keeps the
	// board's stored settings.
	ModeNewBoard Mode = "new-board"
	// ModeRoutine replaces firmware and settings, preserving identity.
	ModeRoutine Mode = "routine"
	// ModeReenrol erases the whole board, then writes the flash set, stored
	// settings and a new identity.
	ModeReenrol Mode = "reenrol"
)

// FlashPart is one part of a release's USB flash set. Names are
// "bootloader", "partitions", "otadata" and "app".
type FlashPart struct {
	Name   string
	Offset uint32
	Size   uint32
	SHA256 string
	Data   []byte
}

// FlashSet is the complete USB flash set for one release.
type FlashSet struct {
	Chip      string
	FlashSize string
	Parts     []FlashPart
}

// PlanOptions carries the board inputs needed to build a plan.
type PlanOptions struct {
	// NVS is the board's current default NVS partition (routine mode).
	NVS []byte
	// Settings are the provisioning key changes to write (routine mode).
	Settings Changes
	// Identity is the identity partition image to write (new board and
	// re-enrol modes).
	Identity []byte
}

// Segment is one ordered write of a plan.
type Segment struct {
	Name   string
	Offset uint32
	Data   []byte
}

// WritePlan is the ordered write plan for a flash. When EraseAll is true the
// whole flash is erased before any segment is written.
type WritePlan struct {
	Segments []Segment
	EraseAll bool
}

// Plan builds the ordered write plan for the given mode and flash set.
func Plan(mode Mode, flashSet FlashSet, opts PlanOptions) (WritePlan, error) {
	return WritePlan{}, ErrNotImplemented
}
