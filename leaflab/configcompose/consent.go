package configcompose

import (
	"math"
	"slices"
	"sort"

	configpb "github.com/whale-net/everything/firmware/proto/config"
)

// MaxBoardSensors is the most sensors a board can take in one DeviceConfig
// (firmware/proto/config.options).
const MaxBoardSensors = 16

// ConsentNeed is what a change needs from the sensor it would retire.
type ConsentNeed string

const (
	NeedName     ConsentNeed = "name"
	NeedHardware ConsentNeed = "hardware"
	NeedCapacity ConsentNeed = "capacity"
)

// Retirement is a quiet sensor a change applies only by retiring.
type Retirement struct {
	SensorID int64
	Name     string
	Need     ConsentNeed
}

// Submission is one owner change request, by any route.
type Submission struct {
	// Plan returns the changes asked of the given state. It is called again
	// with sensors retired, since that can change what a push means.
	Plan func(ComposeInput) []DesiredChange
	// Push holds the entries of a whole-board push, nil otherwise.
	Push []*configpb.SensorConfig
	// Consented are the sensors the submitter agreed to retire.
	Consented []int64
	// Sends is true when a config is published, so board capacity applies.
	Sends bool
}

// Consent is what applying a Submission takes.
type Consent struct {
	// Retire lists every sensor that has to be retired. The change applies only
	// if all of them are consented; see Missing.
	Retire []Retirement
	// Changes are the planned changes, and Input the state they give once Retire
	// has happened.
	Changes []DesiredChange
	Input   ComposeInput
	// Full is true when the board is over capacity and no quiet sensor is left
	// to retire.
	Full bool
	// InUse is the need a change has of a sensor that Holds, which no consent
	// covers; empty when there is none.
	InUse   ConsentNeed
	missing bool
}

// Missing reports whether a needed retirement was not consented to.
func (c Consent) Missing() bool { return c.missing }

// RetireIDs returns the sensor_ids of Retire.
func (c Consent) RetireIDs() []int64 {
	var ids []int64
	for _, r := range c.Retire {
		ids = append(ids, r.SensorID)
	}
	return ids
}

// ConflictsNeedingConsent works out which sensors delivering no readings a
// submission needs the name, hardware position or capacity of. A sensor that
// Holds is never listed; a clash with one is left for Uncarried. in is the
// board's state without the submission.
func ConflictsNeedingConsent(in ComposeInput, sub Submission) Consent {
	var out Consent
	retired := map[int64]bool{}
	// Each pass retires at least one more sensor, so this ends.
	for {
		hyp := withRetired(in, retired)
		changes := sub.Plan(hyp)
		after := hyp
		after.Changes = append(slices.Clone(hyp.Changes), changes...)

		need, inUse := clashes(after, changes, !sub.Sends)
		if sub.Push == nil {
			need = append(need, addsOntoQuiet(after, changes)...)
		}
		need = append(need, movesOntoQuiet(hyp, sub.Push)...)
		if len(need) == 0 && sub.Sends {
			need, out.Full = overCapacity(after, changes, sub.Consented)
		}
		added := false
		for _, r := range need {
			if !retired[r.SensorID] {
				retired[r.SensorID] = true
				out.Retire = append(out.Retire, r)
				out.missing = out.missing || !slices.Contains(sub.Consented, r.SensorID)
				added = true
			}
		}
		if !added {
			out.Changes, out.Input, out.InUse = changes, after, inUse
			return out
		}
	}
}

func withRetired(in ComposeInput, retired map[int64]bool) ComposeInput {
	out := in
	out.Inventory = slices.Clone(in.Inventory)
	for i := range out.Inventory {
		if retired[out.Inventory[i].SensorID] {
			out.Inventory[i].Retired = true
		}
	}
	out.Changes = nil
	for _, c := range in.Changes {
		if c.SensorID == nil || !retired[*c.SensorID] {
			out.Changes = append(out.Changes, c)
		}
	}
	return out
}

// quiet reports whether e is a stored sensor holding nothing.
func quiet(in ComposeInput, e *entry) bool {
	if e.sensorID == 0 {
		return false
	}
	h, ok := in.Holds[e.sensorID]
	if !ok {
		return true
	}
	if h.PollInterval == 0 {
		h.PollInterval = pollDuration(e.cfg)
	}
	return !Holds(h)
}

// clashes lists the quiet sensors whose name or position the new changes take,
// and reports the need they have of a sensor that holds it. stored also counts the name a sensor's row holds, which a write of the name
// to the database collides with.
func clashes(after ComposeInput, changes []DesiredChange, stored bool) (out []Retirement, inUse ConsentNeed) {
	isNew := map[int64]ChangeField{}
	for _, c := range changes {
		isNew[c.ChangeID] = c.Field
	}
	storedName := map[int64]string{}
	for _, inv := range after.Inventory {
		storedName[inv.SensorID] = inv.Name
	}
	entries := applyChanges(baseEntries(after), after.Changes)

	takes := func(e *entry, field ChangeField) bool {
		for _, id := range e.changeIDs {
			if f, ok := isNew[id]; ok && (f == field || f == FieldAdd) {
				return true
			}
		}
		return false
	}

	for _, e := range entries {
		for _, o := range entries {
			if o == e || o.sensorID == 0 {
				continue
			}
			name := e.cfg.GetName()
			var r Retirement
			switch {
			case name != "" && takes(e, FieldName) && !takes(o, FieldName) &&
				(o.cfg.GetName() == name || (stored && storedName[o.sensorID] == name)):
				r = Retirement{o.sensorID, name, NeedName}
			case takes(e, FieldWiring) && !takes(o, FieldWiring) && sameHardware(e.cfg, o.cfg):
				r = Retirement{o.sensorID, o.cfg.GetName(), NeedHardware}
			default:
				continue
			}
			if quiet(after, o) {
				out = append(out, r)
			} else {
				inUse = r.Need
			}
		}
	}
	return out, inUse
}

// addsOntoQuiet covers adding a differently named sensor where a quiet one is
// recorded. A push cannot ask that: an entry there renames the occupant.
func addsOntoQuiet(after ComposeInput, changes []DesiredChange) []Retirement {
	var out []Retirement
	for _, c := range changes {
		if c.Field != FieldAdd || c.Value.GetName() == "" {
			continue
		}
		for _, inv := range after.Inventory {
			e := &entry{sensorID: inv.SensorID, cfg: &configpb.SensorConfig{
				MuxPath: inv.MuxPath, I2CAddress: inv.I2CAddress, SensorType: inv.SensorType,
			}}
			if !inv.Retired && inv.Name != c.Value.GetName() && sameHardware(e.cfg, c.Value) && quiet(after, e) {
				out = append(out, Retirement{inv.SensorID, inv.Name, NeedHardware})
			}
		}
	}
	return out
}

// movesOntoQuiet covers a push naming a delivering sensor at a quiet sensor's
// position: that moves the delivering one there, rather than giving the quiet
// one a name already in use.
func movesOntoQuiet(in ComposeInput, push []*configpb.SensorConfig) []Retirement {
	if len(push) == 0 {
		return nil
	}
	current, _ := composeEntries(in)
	renamedByPush := func(e *entry) bool {
		for _, m := range push {
			if m.GetName() != "" && m.GetName() != e.cfg.GetName() && sameHardware(e.cfg, m) {
				return true
			}
		}
		return false
	}
	var out []Retirement
	for _, m := range push {
		if m.GetName() == "" {
			continue
		}
		for _, a := range current {
			if a.sensorID == 0 || a.cfg.GetName() != m.GetName() || quiet(in, a) || renamedByPush(a) ||
				makeAddrKey(a.cfg.GetI2CAddress(), a.cfg.GetMuxPath()) == makeAddrKey(m.GetI2CAddress(), m.GetMuxPath()) {
				continue
			}
			target := &configpb.SensorConfig{MuxPath: m.GetMuxPath(), I2CAddress: m.GetI2CAddress(), SensorType: a.cfg.GetSensorType()}
			for _, b := range current {
				if b != a && quiet(in, b) && b.cfg.GetName() != m.GetName() && sameHardware(b.cfg, target) {
					out = append(out, Retirement{b.sensorID, b.cfg.GetName(), NeedHardware})
				}
			}
		}
	}
	return out
}

// overCapacity picks quiet sensors to retire until the config fits the board:
// consented ones first, then those silent longest.
func overCapacity(after ComposeInput, changes []DesiredChange, consented []int64) (out []Retirement, full bool) {
	kept, _ := composeEntries(after)
	excess := len(kept) - MaxBoardSensors
	if excess <= 0 {
		return nil, false
	}
	var candidates []*entry
	for _, e := range kept {
		changed := slices.ContainsFunc(changes, func(c DesiredChange) bool {
			return slices.Contains(e.changeIDs, c.ChangeID)
		})
		if quiet(after, e) && !changed {
			candidates = append(candidates, e)
		}
	}
	lastReading := func(e *entry) int64 {
		if h := after.Holds[e.sensorID]; h.LastReadingAt != nil {
			return h.LastReadingAt.UnixNano()
		}
		return math.MinInt64
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if x, y := slices.Contains(consented, a.sensorID), slices.Contains(consented, b.sensorID); x != y {
			return x
		}
		return lastReading(a) < lastReading(b)
	})
	if len(candidates) < excess {
		return nil, true
	}
	for _, e := range candidates[:excess] {
		out = append(out, Retirement{e.sensorID, e.cfg.GetName(), NeedCapacity})
	}
	return out, false
}
