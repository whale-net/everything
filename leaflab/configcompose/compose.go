package configcompose

import (
	"math"
	"sort"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"google.golang.org/protobuf/proto"
)

// ChangeField names the part of a sensor an owner change applies to.
type ChangeField string

const (
	FieldName         ChangeField = "name"
	FieldWiring       ChangeField = "wiring"
	FieldEnabled      ChangeField = "enabled"
	FieldPollInterval ChangeField = "poll_interval"
	FieldAdd          ChangeField = "add" // a sensor the board has not reported yet
)

// DesiredChange is one open, unrejected owner change.
type DesiredChange struct {
	ChangeID int64
	SensorID *int64 // nil for FieldAdd
	Field    ChangeField
	// Value holds only what Field names: name; mux_path and i2c_address;
	// enabled; poll_interval_ms; or the whole sensor for FieldAdd.
	Value    *configpb.SensorConfig
	Accepted bool
	Sent     bool // some config version already carries it
}

// ComposeInput is the desired and accepted state of one board.
type ComposeInput struct {
	Inventory    []InventorySensor
	LastAccepted []*configpb.SensorConfig
	Changes      []DesiredChange
	// Holds is keyed by sensor_id; see Holds.
	Holds map[int64]HoldState
}

// Compose builds the sensor list of every outbound config, API push and
// automatic send alike: it carries every unrejected owner change, excludes
// retired sensors, and never emits two sensors with one name or two claiming
// the same hardware for the same measurement. On a clash the sensor delivering
// readings is kept, then the one with the newest waiting change.
func Compose(in ComposeInput) []*configpb.SensorConfig {
	kept, _ := composeEntries(in)
	out := make([]*configpb.SensorConfig, len(kept))
	for i, e := range kept {
		out[i] = e.cfg
	}
	return out
}

// Uncarried returns the IDs of the changes in in.Changes that Compose could not
// carry because their sensor clashes with one that takes precedence.
func Uncarried(in ComposeInput) []int64 {
	_, dropped := composeEntries(in)
	var ids []int64
	for _, e := range dropped {
		ids = append(ids, e.changeIDs...)
	}
	return ids
}

// ComposedSensor is one candidate sensor of a composed config.
type ComposedSensor struct {
	SensorID  int64 // 0 = not reported by the board
	Config    *configpb.SensorConfig
	ChangeIDs []int64
	// Holding is true while the sensor keeps its name, hardware and capacity: it
	// delivers readings or has a change waiting.
	Holding bool
}

// Resolve is Compose with each entry's identity: kept are the sensors Compose
// emits, dropped the ones a clash leaves out.
func Resolve(in ComposeInput) (kept, dropped []ComposedSensor) {
	k, d := composeEntries(in)
	export := func(entries []*entry) []ComposedSensor {
		var out []ComposedSensor
		for _, e := range entries {
			out = append(out, ComposedSensor{
				SensorID: e.sensorID, Config: e.cfg, ChangeIDs: e.changeIDs,
				Holding: e.waiting > 0 || (e.sensorID != 0 && !quiet(in, e)),
			})
		}
		return out
	}
	return export(k), export(d)
}

// entry is one candidate sensor of a composed config.
type entry struct {
	sensorID  int64 // 0 = not reported by the board
	cfg       *configpb.SensorConfig
	fromLast  bool
	changeIDs []int64
	waiting   int64 // newest unaccepted change_id
	accepted  int64 // newest accepted change_id
}

func (e *entry) note(c DesiredChange) {
	e.changeIDs = append(e.changeIDs, c.ChangeID)
	if c.Accepted {
		e.accepted = max(e.accepted, c.ChangeID)
	} else {
		e.waiting = max(e.waiting, c.ChangeID)
	}
}

// sameHardware reports whether two entries claim the same position for the same
// measurement. An unset sensor_type matches any.
func sameHardware(a, b *configpb.SensorConfig) bool {
	return makeAddrKey(a.GetI2CAddress(), a.GetMuxPath()) == makeAddrKey(b.GetI2CAddress(), b.GetMuxPath()) &&
		(a.GetSensorType() == b.GetSensorType() || a.GetSensorType() == 0 || b.GetSensorType() == 0)
}

func baseEntries(in ComposeInput) []*entry {
	var live, retired []*entry
	for _, inv := range in.Inventory {
		e := &entry{sensorID: inv.SensorID, cfg: &configpb.SensorConfig{
			MuxPath:    inv.MuxPath,
			I2CAddress: inv.I2CAddress,
			Name:       inv.Name,
			SensorType: inv.SensorType,
			RegionId:   regionIDToUint32(inv.RegionID),
			ChipType:   inv.ChipType,
		}}
		if inv.Retired {
			retired = append(retired, e)
		} else {
			live = append(live, e)
		}
	}
	inventory := len(live)

	for _, la := range in.LastAccepted {
		var matches, named []*entry
		types := map[firmwarepb.SensorType]bool{}
		for _, e := range live[:inventory] {
			if !sameHardware(e.cfg, la) {
				continue
			}
			matches = append(matches, e)
			types[e.cfg.GetSensorType()] = true
			if e.cfg.GetName() == la.GetName() {
				named = append(named, e)
			}
		}
		if la.GetSensorType() == 0 && len(types) > 1 {
			continue // cannot tell which measurement it means
		}
		if len(named) > 0 {
			matches = named
		}
		if len(matches) == 0 {
			if !matchesAny(retired, la) {
				live = append(live, &entry{cfg: proto.Clone(la).(*configpb.SensorConfig), fromLast: true})
			}
			continue
		}
		// A name another sensor now holds has moved off this position; sending
		// it here too would drop one of the two as a clash.
		moved := len(named) == 0 && holdsName(live[:inventory], la.GetName())
		for _, e := range matches {
			cfg := proto.Clone(la).(*configpb.SensorConfig)
			if moved {
				cfg.Name = e.cfg.GetName()
			}
			if cfg.SensorType == 0 {
				cfg.SensorType = e.cfg.SensorType
			}
			if cfg.ChipType == 0 {
				cfg.ChipType = e.cfg.ChipType
			}
			e.cfg, e.fromLast = cfg, true
		}
	}
	return live
}

// holdsName reports whether any entry has the non-empty name.
func holdsName(entries []*entry, name string) bool {
	for _, e := range entries {
		if name != "" && e.cfg.GetName() == name {
			return true
		}
	}
	return false
}

func matchesAny(entries []*entry, sc *configpb.SensorConfig) bool {
	for _, e := range entries {
		if sameHardware(e.cfg, sc) || (sc.GetName() != "" && e.cfg.GetName() == sc.GetName()) {
			return true
		}
	}
	return false
}

func applyChanges(entries []*entry, changes []DesiredChange) []*entry {
	ordered := append([]DesiredChange(nil), changes...)
	// Adds go first so that a later per-field change lands on top of them.
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if (a.Field == FieldAdd) != (b.Field == FieldAdd) {
			return a.Field == FieldAdd
		}
		return a.ChangeID < b.ChangeID
	})
	for _, c := range ordered {
		v := c.Value
		if c.Field == FieldAdd {
			found := false
			for _, e := range entries {
				if sameHardware(e.cfg, v) {
					e.cfg = applyOverride(e.cfg, withWiring(v, e.cfg))
					e.note(c)
					found = true
				}
			}
			if !found {
				e := &entry{cfg: proto.Clone(v).(*configpb.SensorConfig)}
				e.note(c)
				entries = append(entries, e)
			}
			continue
		}
		for _, e := range entries {
			if c.SensorID == nil || e.sensorID != *c.SensorID {
				continue
			}
			switch c.Field {
			case FieldName:
				e.cfg.Name = v.GetName()
			case FieldEnabled:
				e.cfg.Enabled = v.Enabled
			case FieldPollInterval:
				e.cfg.PollIntervalMs = v.GetPollIntervalMs()
			case FieldWiring:
				e.cfg.MuxPath, e.cfg.I2CAddress = v.GetMuxPath(), v.GetI2CAddress()
				if v.GetChipType() != 0 {
					e.cfg.ChipType = v.GetChipType()
				}
				if v.GetSensorType() != 0 {
					e.cfg.SensorType = v.GetSensorType()
				}
			}
			e.note(c)
		}
	}
	return entries
}

// withWiring returns v carrying base's wiring, so applyOverride keeps it.
func withWiring(v, base *configpb.SensorConfig) *configpb.SensorConfig {
	out := proto.Clone(v).(*configpb.SensorConfig)
	out.MuxPath, out.I2CAddress = base.GetMuxPath(), base.GetI2CAddress()
	return out
}

func composeEntries(in ComposeInput) (kept, dropped []*entry) {
	entries := applyChanges(baseEntries(in), in.Changes)

	lastReading := func(e *entry) int64 {
		if h := in.Holds[e.sensorID]; h.LastReadingAt != nil {
			return h.LastReadingAt.UnixNano()
		}
		return math.MinInt64
	}
	delivering := func(e *entry) bool {
		h, ok := in.Holds[e.sensorID]
		if !ok {
			return false
		}
		if h.PollInterval == 0 {
			h.PollInterval = pollDuration(e.cfg)
		}
		return Delivering(h)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if x, y := delivering(a), delivering(b); x != y {
			return x
		}
		if a.waiting != b.waiting {
			return a.waiting > b.waiting
		}
		if a.accepted != b.accepted {
			return a.accepted > b.accepted
		}
		if x, y := lastReading(a), lastReading(b); x != y {
			return x > y
		}
		if a.fromLast != b.fromLast {
			return a.fromLast
		}
		return a.sensorID > b.sensorID
	})

next:
	for _, e := range entries {
		for _, k := range kept {
			if (e.cfg.GetName() != "" && e.cfg.GetName() == k.cfg.GetName()) || sameHardware(e.cfg, k.cfg) {
				dropped = append(dropped, e)
				continue next
			}
		}
		kept = append(kept, e)
	}
	sort.Slice(kept, func(i, j int) bool {
		return hwKeyOf(kept[i].cfg) < hwKeyOf(kept[j].cfg)
	})
	return kept, dropped
}

func hwKeyOf(sc *configpb.SensorConfig) hwKey {
	return makeHWKey(sc.GetI2CAddress(), sc.GetMuxPath(), sc.GetSensorType())
}

// HardwareKey identifies a position and measurement, for changes to a sensor
// the board has not reported yet.
func HardwareKey(sc *configpb.SensorConfig) string { return "hw:" + string(hwKeyOf(sc)) }

// SameSensors reports whether two sensor lists ask the board for the same
// thing. region_id is ignored: the device does not read it.
func SameSensors(a, b []*configpb.SensorConfig) bool {
	if len(a) != len(b) {
		return false
	}
	normalize := func(in []*configpb.SensorConfig) []*configpb.SensorConfig {
		out := make([]*configpb.SensorConfig, len(in))
		for i, sc := range in {
			out[i] = proto.Clone(sc).(*configpb.SensorConfig)
			out[i].RegionId = 0
		}
		sort.SliceStable(out, func(i, j int) bool { return hwKeyOf(out[i]) < hwKeyOf(out[j]) })
		return out
	}
	x, y := normalize(a), normalize(b)
	for i := range x {
		if !proto.Equal(x[i], y[i]) {
			return false
		}
	}
	return true
}
