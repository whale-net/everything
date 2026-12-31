package browserflash

import "fmt"

// Mode selects how the board is flashed.
type Mode string

const (
	// ModeNewBoard writes a new identity before the flash set and keeps the
	// board's stored LeafLab settings.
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

var requiredFlashPartNames = []string{"bootloader", "partitions", "otadata", "app"}

func flashParts(flashSet FlashSet) (map[string]FlashPart, error) {
	required := requiredFlashPartNames
	parts := map[string]FlashPart{}
	for _, p := range flashSet.Parts {
		if p.Name == "identity" {
			return nil, fmt.Errorf("browserflash: flash set must not contain identity")
		}
		if _, dup := parts[p.Name]; dup {
			return nil, fmt.Errorf("browserflash: duplicate flash part %q", p.Name)
		}
		if p.Offset >= IdentityPartitionOffset && p.Offset < IdentityPartitionOffset+IdentityPartitionSize {
			return nil, fmt.Errorf("browserflash: flash part %q overlaps the identity partition", p.Name)
		}
		if len(p.Data) == 0 {
			return nil, fmt.Errorf("browserflash: flash part %q has no data", p.Name)
		}
		if p.Size != 0 && uint32(len(p.Data)) != p.Size {
			return nil, fmt.Errorf("browserflash: flash part %q size %d does not match data length %d", p.Name, p.Size, len(p.Data))
		}
		parts[p.Name] = p
	}
	for _, name := range required {
		if _, ok := parts[name]; !ok {
			return nil, fmt.Errorf("browserflash: flash set is missing %q", name)
		}
	}
	return parts, nil
}

func nvsSegments(base []byte, settings Changes) ([]Segment, error) {
	if len(base) == 0 {
		if len(settings) == 0 {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: NVS image required for settings", ErrInvalidNVS)
	}
	st, err := parseNVS(base)
	if err != nil {
		return nil, err
	}
	// Factory or other firmware's leftovers may leave no free page to patch,
	// and hold nothing to keep, so replace the whole partition.
	if len(settings) > 0 && len(base) == NVSPartitionSize && !st.hasLeafLabData() {
		fresh, err := applyChanges(settings)
		if err != nil {
			return nil, err
		}
		return []Segment{{Name: "nvs", Offset: NVSPartitionOffset, Data: fresh}}, nil
	}
	updated, err := ApplySettings(base, settings)
	if err != nil {
		return nil, err
	}
	var segs []Segment
	for off := 0; off+NVSPageSize <= len(updated); off += NVSPageSize {
		if string(updated[off:off+NVSPageSize]) == string(base[off:off+NVSPageSize]) {
			continue
		}
		segs = append(segs, Segment{
			Name:   "nvs",
			Offset: uint32(NVSPartitionOffset + off),
			Data:   append([]byte(nil), updated[off:off+NVSPageSize]...),
		})
	}
	return segs, nil
}

func validateIdentity(identity []byte) error {
	if len(identity) != IdentityPartitionSize {
		return fmt.Errorf("%w: identity image length %d, want %d", ErrInvalidNVS, len(identity), IdentityPartitionSize)
	}
	return nil
}

// Plan builds the ordered write plan for the given mode and flash set.
func Plan(mode Mode, flashSet FlashSet, opts PlanOptions) (WritePlan, error) {
	parts, err := flashParts(flashSet)
	if err != nil {
		return WritePlan{}, err
	}
	base := []Segment{
		{Name: "bootloader", Offset: parts["bootloader"].Offset, Data: append([]byte(nil), parts["bootloader"].Data...)},
		{Name: "partitions", Offset: parts["partitions"].Offset, Data: append([]byte(nil), parts["partitions"].Data...)},
		{Name: "app", Offset: parts["app"].Offset, Data: append([]byte(nil), parts["app"].Data...)},
		{Name: "otadata", Offset: parts["otadata"].Offset, Data: append([]byte(nil), parts["otadata"].Data...)},
	}

	var plan WritePlan
	switch mode {
	case ModeRoutine:
		if len(opts.NVS) > 0 {
			segs, err := nvsSegments(opts.NVS, opts.Settings)
			if err != nil {
				return WritePlan{}, err
			}
			plan.Segments = append(plan.Segments, base...)
			plan.Segments = append(plan.Segments, segs...)
		} else {
			if len(opts.Settings) > 0 {
				return WritePlan{}, fmt.Errorf("%w: routine plan needs the board NVS", ErrInvalidNVS)
			}
			plan.Segments = append(plan.Segments, base...)
		}
		plan.EraseAll = false
	case ModeNewBoard:
		if err := validateIdentity(opts.Identity); err != nil {
			return WritePlan{}, err
		}
		plan.Segments = append(plan.Segments, Segment{
			Name:   "identity",
			Offset: IdentityPartitionOffset,
			Data:   append([]byte(nil), opts.Identity...),
		})
		plan.Segments = append(plan.Segments, base...)
		segs, err := nvsSegments(opts.NVS, opts.Settings)
		if err != nil {
			return WritePlan{}, err
		}
		plan.Segments = append(plan.Segments, segs...)
		plan.EraseAll = false
	case ModeReenrol:
		if err := validateIdentity(opts.Identity); err != nil {
			return WritePlan{}, err
		}
		plan.Segments = append(plan.Segments, base...)
		if len(opts.Settings) > 0 {
			fresh, err := applyChanges(opts.Settings)
			if err != nil {
				return WritePlan{}, err
			}
			plan.Segments = append(plan.Segments, Segment{
				Name:   "nvs",
				Offset: NVSPartitionOffset,
				Data:   fresh,
			})
		}
		plan.Segments = append(plan.Segments, Segment{
			Name:   "identity",
			Offset: IdentityPartitionOffset,
			Data:   append([]byte(nil), opts.Identity...),
		})
		plan.EraseAll = true
	default:
		return WritePlan{}, fmt.Errorf("browserflash: unknown mode %q", mode)
	}
	return plan, nil
}
