package configcompose

import (
	"math"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	"google.golang.org/protobuf/proto"
)

// PlanChanges returns the owner changes a whole-board push asks for: only what
// differs from what would be sent without it. A sensor named at new hardware is
// that sensor rewired. The changes carry placeholder IDs ranking them newest.
func PlanChanges(in ComposeInput, overrides []*configpb.SensorConfig) []DesiredChange {
	current, _ := composeEntries(in)
	currentCfgs := make([]*configpb.SensorConfig, len(current))
	for i, e := range current {
		currentCfgs[i] = e.cfg
	}
	merged := ComposeDesiredSensors(nil, currentCfgs, overrides)

	find := func(sc *configpb.SensorConfig) *entry {
		var loose *entry
		for _, e := range current {
			if hwKeyOf(e.cfg) == hwKeyOf(sc) {
				return e
			}
			if sameHardware(e.cfg, sc) {
				loose = e
			}
		}
		return loose
	}
	renamed := map[*entry]bool{}
	for _, m := range merged {
		if e := find(m); e != nil && e.cfg.GetName() != m.GetName() {
			renamed[e] = true
		}
	}

	var changes []DesiredChange
	add := func(e *entry, field ChangeField, value *configpb.SensorConfig) {
		c := DesiredChange{Field: field, Value: value}
		if e != nil && e.sensorID != 0 {
			id := e.sensorID
			c.SensorID = &id
		} else {
			// Not a reported sensor: the whole entry is the wanted value.
			c.Field, c.Value = FieldAdd, value
		}
		changes = append(changes, c)
	}
	diff := func(e *entry, m *configpb.SensorConfig) {
		old := e.cfg
		differs := map[ChangeField]*configpb.SensorConfig{}
		if m.GetName() != old.GetName() {
			differs[FieldName] = &configpb.SensorConfig{Name: m.GetName()}
		}
		if m.Enabled != nil && m.GetEnabled() != (old.Enabled == nil || old.GetEnabled()) {
			differs[FieldEnabled] = &configpb.SensorConfig{Enabled: m.Enabled}
		}
		if m.GetPollIntervalMs() != old.GetPollIntervalMs() {
			differs[FieldPollInterval] = &configpb.SensorConfig{PollIntervalMs: m.GetPollIntervalMs()}
		}
		if makeAddrKey(m.GetI2CAddress(), m.GetMuxPath()) != makeAddrKey(old.GetI2CAddress(), old.GetMuxPath()) ||
			m.GetChipType() != old.GetChipType() || m.GetSensorType() != old.GetSensorType() {
			differs[FieldWiring] = &configpb.SensorConfig{
				MuxPath: m.GetMuxPath(), I2CAddress: m.GetI2CAddress(),
				ChipType: m.GetChipType(), SensorType: m.GetSensorType(),
			}
		}
		if len(differs) == 0 {
			return
		}
		if e.sensorID == 0 {
			add(e, FieldAdd, proto.Clone(m).(*configpb.SensorConfig))
			return
		}
		for _, f := range []ChangeField{FieldName, FieldWiring, FieldEnabled, FieldPollInterval} {
			if v, ok := differs[f]; ok {
				add(e, f, v)
			}
		}
	}

	for _, m := range merged {
		if e := find(m); e != nil {
			diff(e, m)
			continue
		}
		var moved *entry
		for _, e := range current {
			compatible := func(a, b int32) bool { return a == b || a == 0 || b == 0 }
			if e.sensorID != 0 && !renamed[e] && m.GetName() != "" && e.cfg.GetName() == m.GetName() &&
				compatible(int32(e.cfg.GetSensorType()), int32(m.GetSensorType())) &&
				compatible(int32(e.cfg.GetChipType()), int32(m.GetChipType())) {
				moved = e
			}
		}
		if moved == nil {
			add(nil, FieldAdd, proto.Clone(m).(*configpb.SensorConfig))
			continue
		}
		// Unset fields on the push keep the sensor's current values.
		wanted := applyOverride(moved.cfg, m)
		diff(moved, wanted)
	}

	for i := range changes {
		changes[i].ChangeID = math.MaxInt64 - int64(len(changes)-1-i)
	}
	return changes
}
