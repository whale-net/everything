package main

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
)

// RefusalReason types why a sensor change was refused. It travels as the reason
// of an ErrorInfo detail, so every caller surfaces the same one.
type RefusalReason string

const (
	RefusalNotOwner        RefusalReason = "NOT_OWNER"
	RefusalNameInvalid     RefusalReason = "NAME_INVALID"
	RefusalNameTooLong     RefusalReason = "NAME_TOO_LONG"
	RefusalNameHeld        RefusalReason = "NAME_HELD"
	RefusalHardwareHeld    RefusalReason = "HARDWARE_HELD"
	RefusalAddressSplit    RefusalReason = "ADDRESS_DIRECT_AND_MUXED"
	RefusalCascadedMux     RefusalReason = "CASCADED_MUX"
	RefusalCapacity        RefusalReason = "CAPACITY"
	RefusalSensorLeftOut   RefusalReason = "SENSOR_LEFT_OUT"
	RefusalInvalidArgument RefusalReason = "INVALID_REQUEST"
)

const (
	refusalDomain = "leaflab"
	// reservedNameChars are MQTT topic and routing-key syntax.
	reservedNameChars = "./+#"
)

func refusal(code codes.Code, reason RefusalReason, format string, args ...any) error {
	st := status.Newf(code, format, args...)
	withDetail, err := st.WithDetails(&errdetails.ErrorInfo{Reason: string(reason), Domain: refusalDomain})
	if err != nil {
		return st.Err()
	}
	return withDetail.Err()
}

func refused(reason RefusalReason, format string, args ...any) error {
	return refusal(codes.FailedPrecondition, reason, format, args...)
}

func invalid(reason RefusalReason, format string, args ...any) error {
	return refusal(codes.InvalidArgument, reason, format, args...)
}

// authorizeSensorChange is authorizeBoardWrite with a typed non-owner refusal.
func (s *LeafLabAPIServer) authorizeSensorChange(ctx context.Context, boardID int64) error {
	_, err := s.authorizeBoardWrite(ctx, boardID)
	if st, ok := status.FromError(err); ok && st.Code() == codes.PermissionDenied {
		return refusal(codes.PermissionDenied, RefusalNotOwner, "%s", st.Message())
	}
	return err
}

// ValidateSensorChange refuses a change the board cannot apply, before anything
// is saved or sent. in is the board's state without the change, waiting changes
// included. On success the returned Consent holds the changes to record, the
// state to compose from and the sensors to retire.
func ValidateSensorChange(in configcompose.ComposeInput, sub configcompose.Submission) (configcompose.Consent, error) {
	consent := configcompose.ConflictsNeedingConsent(in, sub)
	// Quiet sensors in the way are already retired in consent.Input, so what
	// clashes below cannot be consented away.
	v := newChangeCheck(in, consent, sub.Push != nil)
	for _, check := range []func() error{v.names, v.muxDepth, v.hardware, v.leftOut} {
		if err := check(); err != nil {
			return consent, err
		}
	}
	switch {
	case consent.InUse == configcompose.NeedName:
		return consent, refused(RefusalNameHeld, "change clashes with the name of a sensor that is in use")
	case consent.InUse != "":
		return consent, refused(RefusalHardwareHeld, "change clashes with the %s of a sensor that is in use", consent.InUse)
	case consent.Full:
		return consent, refused(RefusalCapacity, "board takes at most %s and none can be retired", consent.Limit)
	case consent.Missing():
		return consent, retireConsentError(consent.Retire)
	}
	return consent, nil
}

// changeCheck compares the board's sensors before and after a change.
type changeCheck struct {
	changes      []configcompose.DesiredChange
	inventory    []configcompose.InventorySensor
	before       []configcompose.ComposedSensor // as composed now
	after        []configcompose.ComposedSensor // kept, then dropped
	afterDropped []configcompose.ComposedSensor
	push         bool
}

func newChangeCheck(in configcompose.ComposeInput, consent configcompose.Consent, push bool) changeCheck {
	before, _ := configcompose.Resolve(in)
	kept, dropped := configcompose.Resolve(consent.Input)
	return changeCheck{
		changes: consent.Changes, inventory: in.Inventory, before: before,
		after: append(slices.Clone(kept), dropped...), afterDropped: dropped, push: push,
	}
}

func describeSensor(s configcompose.ComposedSensor) string {
	if s.SensorID == 0 {
		return fmt.Sprintf("%q (waiting for the board)", s.Config.GetName())
	}
	return fmt.Sprintf("%q (sensor %d)", s.Config.GetName(), s.SensorID)
}

func carries(s configcompose.ComposedSensor, c configcompose.DesiredChange) bool {
	return slices.Contains(s.ChangeIDs, c.ChangeID)
}

// ownSensor reports whether s is the stored sensor c changes.
func ownSensor(s configcompose.ComposedSensor, c configcompose.DesiredChange) bool {
	return c.SensorID != nil && s.SensorID == *c.SensorID
}

func samePosition(a, b *configpb.SensorConfig) bool {
	return a.GetI2CAddress() == b.GetI2CAddress() && sameMux(a.GetMuxPath(), b.GetMuxPath())
}

func sameMux(a, b []*configpb.MuxHop) bool {
	return slices.EqualFunc(a, b, func(x, y *configpb.MuxHop) bool { return proto.Equal(x, y) })
}

// sameMeasurement treats an unset sensor type as matching any.
func sameMeasurement(a, b *configpb.SensorConfig) bool {
	x, y := a.GetSensorType(), b.GetSensorType()
	return x == y || x == 0 || y == 0
}

func occupies(a, b *configpb.SensorConfig) bool {
	return samePosition(a, b) && (sameMeasurement(a, b) || configcompose.OtherChipAt(a, b))
}

// names refuses a given name that is malformed or held.
func (v changeCheck) names() error {
	for i, c := range v.changes {
		if c.Field != configcompose.FieldName && c.Field != configcompose.FieldAdd {
			continue
		}
		name := c.Value.GetName()
		if name == "" {
			continue
		}
		// A push repeating a sensor's own name is not giving it one.
		if v.push && c.Field == configcompose.FieldAdd && slices.ContainsFunc(v.before, func(b configcompose.ComposedSensor) bool {
			return b.Config.GetName() == name && occupies(b.Config, c.Value)
		}) {
			continue
		}
		if strings.ContainsAny(name, reservedNameChars) {
			return invalid(RefusalNameInvalid, "sensor name %q must not contain '.', '/', '+' or '#'", name)
		}
		if len(name) > configcompose.MaxSensorNameBytes {
			return invalid(RefusalNameTooLong, "sensor name %q is longer than the %d bytes the board accepts",
				name, configcompose.MaxSensorNameBytes)
		}
		held := func(by configcompose.ComposedSensor) error {
			return refused(RefusalNameHeld, "sensor name %q is held by %s", name, describeSensor(by))
		}
		for _, a := range v.after {
			if a.Holding && a.Config.GetName() == name && !carries(a, c) && !ownSensor(a, c) {
				return held(a)
			}
		}
		if v.push {
			continue // a push may swap names between sensors
		}
		for _, b := range v.before {
			// The stored name is what the board reports until a rename reaches it.
			if b.Holding && !ownSensor(b, c) && (b.Config.GetName() == name || v.storedName(b.SensorID) == name) {
				return held(b)
			}
		}
		for _, o := range v.changes[:i] {
			if o.Value.GetName() == name {
				return refused(RefusalNameHeld, "sensor name %q is given twice", name)
			}
		}
	}
	return nil
}

func (v changeCheck) storedName(sensorID int64) string {
	for _, inv := range v.inventory {
		if inv.SensorID == sensorID && sensorID != 0 {
			return inv.Name
		}
	}
	return ""
}

func movesHardware(c configcompose.DesiredChange) bool {
	return c.Field == configcompose.FieldWiring || c.Field == configcompose.FieldAdd
}

func (v changeCheck) muxDepth() error {
	for _, c := range v.changes {
		if movesHardware(c) && len(c.Value.GetMuxPath()) > 1 {
			return refused(RefusalCascadedMux, "sensor %q needs a cascaded mux, which is not supported", v.changedName(c))
		}
	}
	return nil
}

func (v changeCheck) changedName(c configcompose.DesiredChange) string {
	for _, a := range v.after {
		if carries(a, c) {
			return a.Config.GetName()
		}
	}
	return c.Value.GetName()
}

// hardware refuses a change onto hardware another sensor holds, or one that
// puts an address on both the root bus and a mux channel.
func (v changeCheck) hardware() error {
	held := func(c configcompose.DesiredChange, by configcompose.ComposedSensor) error {
		return refused(RefusalHardwareHeld, "sensor %q would occupy hardware held by %s",
			v.changedName(c), describeSensor(by))
	}
	for i, c := range v.changes {
		if !movesHardware(c) {
			continue
		}
		for _, a := range v.after {
			if !carries(a, c) {
				continue
			}
			for _, b := range v.after {
				if !b.Holding || carries(b, c) || (b.SensorID != 0 && b.SensorID == a.SensorID) {
					continue
				}
				if occupies(a.Config, b.Config) {
					return held(c, b)
				}
				if configcompose.DirectAndMuxed(a.Config, b.Config) {
					return refused(RefusalAddressSplit,
						"I2C address 0x%02x would be both on the direct bus and behind a mux channel, with %s",
						a.Config.GetI2CAddress(), describeSensor(b))
				}
			}
		}
		if v.push || c.Field != configcompose.FieldAdd {
			continue
		}
		// An add merges onto whatever is composed at its hardware.
		for _, b := range v.before {
			if b.Holding && occupies(c.Value, b.Config) {
				return held(c, b)
			}
		}
		for _, o := range v.changes[:i] {
			if o.Field == configcompose.FieldAdd && occupies(c.Value, o.Value) {
				return refused(RefusalHardwareHeld, "sensors %q and %q would occupy the same hardware",
					o.Value.GetName(), c.Value.GetName())
			}
		}
	}
	return nil
}

// leftOut refuses a change after which the board would not apply a sensor that
// is holding, or one of the change's own.
func (v changeCheck) leftOut() error {
	for _, d := range v.afterDropped {
		if slices.ContainsFunc(v.changes, func(c configcompose.DesiredChange) bool { return carries(d, c) }) {
			return refused(RefusalSensorLeftOut, "board would leave out %s", describeSensor(d))
		}
	}
	kept := v.after[:len(v.after)-len(v.afterDropped)]
	// A config naming chip types has the board build a driver per entry. One
	// without only patches a compiled-in board's sensors.
	buildsDrivers := slices.ContainsFunc(v.changes, func(c configcompose.DesiredChange) bool {
		return movesHardware(c) && c.Value.GetChipType() != 0
	})
	for _, b := range v.before {
		if !b.Holding {
			continue
		}
		i := slices.IndexFunc(kept, func(a configcompose.ComposedSensor) bool {
			if b.SensorID != 0 {
				return a.SensorID == b.SensorID
			}
			return a.Config.GetName() == b.Config.GetName() || occupies(a.Config, b.Config)
		})
		if i < 0 {
			return refused(RefusalSensorLeftOut, "board would leave out %s", describeSensor(b))
		}
		sc := kept[i].Config
		if buildsDrivers && (sc.GetChipType() == 0 || sc.GetI2CAddress() == 0 || sc.GetI2CAddress() > math.MaxUint8) {
			return refused(RefusalSensorLeftOut,
				"board would leave out %s: its chip type or I2C address is unknown", describeSensor(b))
		}
	}
	return nil
}

func validWiring(i2cAddress uint32, mux *configpb.MuxHop) ([]*configpb.MuxHop, error) {
	const maxI2CAddress, maxMuxChannel = 0x7f, 7
	if i2cAddress == 0 || i2cAddress > maxI2CAddress {
		return nil, invalid(RefusalInvalidArgument, "i2c_address must be between 0x01 and 0x7f")
	}
	if mux == nil {
		return nil, nil
	}
	if mux.GetMuxAddress() == 0 || mux.GetMuxAddress() > maxI2CAddress || mux.GetMuxChannel() > maxMuxChannel {
		return nil, invalid(RefusalInvalidArgument, "mux must have an address between 0x01 and 0x7f and a channel between 0 and 7")
	}
	return []*configpb.MuxHop{mux}, nil
}

// planned gives changes the placeholder IDs that rank them newest.
func planned(changes []configcompose.DesiredChange) []configcompose.DesiredChange {
	for i := range changes {
		changes[i].ChangeID = math.MaxInt64 - int64(len(changes)-1-i)
	}
	return changes
}

func addChipSubmission(req *pb.AddSensorChipRequest) (configcompose.Submission, error) {
	var none configcompose.Submission
	mux, err := validWiring(req.I2CAddress, req.Mux)
	if err != nil {
		return none, err
	}
	if req.ChipType == 0 {
		return none, invalid(RefusalInvalidArgument, "chip_type is required")
	}
	if len(req.Sensors) == 0 {
		return none, invalid(RefusalInvalidArgument, "at least one sensor is required")
	}
	changes := make([]configcompose.DesiredChange, len(req.Sensors))
	for i, s := range req.Sensors {
		if strings.TrimSpace(s.GetName()) == "" {
			return none, invalid(RefusalNameInvalid, "name must not be empty")
		}
		changes[i] = configcompose.DesiredChange{Field: configcompose.FieldAdd, Value: &configpb.SensorConfig{
			Name: s.GetName(), SensorType: s.GetSensorType(), ChipType: req.ChipType,
			I2CAddress: req.I2CAddress, MuxPath: mux,
		}}
	}
	changes = planned(changes)
	return configcompose.Submission{
		Plan:      func(configcompose.ComposeInput) []configcompose.DesiredChange { return changes },
		Consented: req.RetireSensorIds,
		Sends:     true,
	}, nil
}

// chipSensors returns the sensors composed on the chip that carries sensorID,
// reported by the board or not, and that sensor's config.
func chipSensors(in configcompose.ComposeInput, sensorID int64) ([]configcompose.ComposedSensor, *configpb.SensorConfig, error) {
	sensors, _ := configcompose.Resolve(in)
	i := slices.IndexFunc(sensors, func(s configcompose.ComposedSensor) bool { return s.SensorID == sensorID })
	if i < 0 {
		return nil, nil, refused(RefusalSensorLeftOut, "sensor %d is not part of the board's configuration", sensorID)
	}
	target := sensors[i].Config
	if target.GetChipType() == 0 {
		return nil, nil, refused(RefusalSensorLeftOut, "board would leave out %s: its chip type is unknown",
			describeSensor(sensors[i]))
	}
	var out []configcompose.ComposedSensor
	for _, s := range sensors {
		// An unreported entry with no name cannot be told from the one it replaces.
		if s.SensorID == 0 && s.Config.GetName() == "" {
			continue
		}
		if samePosition(s.Config, target) && !configcompose.OtherChipAt(s.Config, target) {
			out = append(out, s)
		}
	}
	return out, target, nil
}

// replacedAdds returns the waiting adds of sensors, which a move of them
// replaces: an add is keyed by the hardware it names.
func replacedAdds(in configcompose.ComposeInput, sensors []configcompose.ComposedSensor) []int64 {
	var out []int64
	for _, c := range in.Changes {
		if c.Field == configcompose.FieldAdd && slices.ContainsFunc(sensors, func(s configcompose.ComposedSensor) bool {
			return slices.Contains(s.ChangeIDs, c.ChangeID)
		}) {
			out = append(out, c.ChangeID)
		}
	}
	return out
}

func withoutChanges(in configcompose.ComposeInput, ids []int64) configcompose.ComposeInput {
	in.Changes = slices.DeleteFunc(slices.Clone(in.Changes), func(c configcompose.DesiredChange) bool {
		return slices.Contains(ids, c.ChangeID)
	})
	return in
}

// rewireSubmission moves every sensor on the chip that carries req.SensorId. It
// is validated against in without the adds it replaces.
func rewireSubmission(in configcompose.ComposeInput, req *pb.RewireChipRequest) (configcompose.Submission, error) {
	var none configcompose.Submission
	mux, err := validWiring(req.I2CAddress, req.Mux)
	if err != nil {
		return none, err
	}
	sensors, target, err := chipSensors(in, req.SensorId)
	if err != nil {
		return none, err
	}
	var changes []configcompose.DesiredChange
	for _, s := range sensors {
		if s.SensorID == 0 {
			// The board has not reported it, so the whole sensor is re-added.
			moved := proto.Clone(s.Config).(*configpb.SensorConfig)
			moved.I2CAddress, moved.MuxPath, moved.ChipType = req.I2CAddress, mux, target.GetChipType()
			changes = append(changes, configcompose.DesiredChange{Field: configcompose.FieldAdd, Value: moved})
			continue
		}
		id := s.SensorID
		changes = append(changes, configcompose.DesiredChange{
			SensorID: &id, Field: configcompose.FieldWiring,
			Value: &configpb.SensorConfig{
				I2CAddress: req.I2CAddress, MuxPath: mux,
				ChipType: target.GetChipType(), SensorType: s.Config.GetSensorType(),
			},
		})
	}
	changes = planned(changes)
	return configcompose.Submission{
		Plan:      func(configcompose.ComposeInput) []configcompose.DesiredChange { return changes },
		Consented: req.RetireSensorIds,
		Sends:     true,
	}, nil
}

func renameSubmission(req *pb.RenameSensorRequest) configcompose.Submission {
	changes := planned([]configcompose.DesiredChange{{
		SensorID: &req.SensorId, Field: configcompose.FieldName,
		Value: &configpb.SensorConfig{Name: req.Name},
	}})
	return configcompose.Submission{
		Plan:      func(configcompose.ComposeInput) []configcompose.DesiredChange { return changes },
		Consented: req.RetireSensorIds,
	}
}

// pushSubmission is a whole-board push. identified_sensors entries are applied
// to their sensor first, and sensors entries are planned on top of them.
func pushSubmission(in configcompose.ComposeInput, req *pb.PushDeviceConfigRequest) (configcompose.Submission, error) {
	identified, err := identifiedChanges(in, req.IdentifiedSensors)
	if err != nil {
		return configcompose.Submission{}, err
	}
	return configcompose.Submission{
		Plan: func(in configcompose.ComposeInput) []configcompose.DesiredChange {
			changes := planned(slices.Clone(identified))
			if len(req.Sensors) > 0 {
				in.Changes = append(slices.Clone(in.Changes), changes...)
				changes = append(changes, configcompose.PlanChanges(in, req.Sensors)...)
			}
			return planned(changes)
		},
		Push:      req.Sensors,
		Consented: req.RetireSensorIds,
		Sends:     true,
	}, nil
}

// identifiedChanges are the wanted values of entries naming a sensor by id:
// only what differs from what the board is already wanted to have. An unset
// field keeps its value; an i2c_address moves the sensor to that address and
// the entry's mux_path (empty = root bus).
func identifiedChanges(in configcompose.ComposeInput, entries []*pb.IdentifiedSensor) ([]configcompose.DesiredChange, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	sensors, _ := configcompose.Resolve(in)
	seen := map[int64]bool{}
	var changes []configcompose.DesiredChange
	for _, entry := range entries {
		id, cfg := entry.GetSensorId(), entry.GetConfig()
		if id == 0 || cfg == nil {
			return nil, invalid(RefusalInvalidArgument, "identified_sensors entries need a sensor_id and a config")
		}
		if seen[id] {
			return nil, invalid(RefusalInvalidArgument, "sensor %d is identified twice", id)
		}
		seen[id] = true
		i := slices.IndexFunc(sensors, func(s configcompose.ComposedSensor) bool { return s.SensorID == id })
		if i < 0 {
			return nil, refused(RefusalSensorLeftOut, "sensor %d is not part of the board's configuration", id)
		}
		current := sensors[i].Config
		if t := cfg.GetSensorType(); t != 0 && t != current.GetSensorType() {
			return nil, invalid(RefusalInvalidArgument, "sensor %d measures %s, not %s", id, current.GetSensorType(), t)
		}
		add := func(field configcompose.ChangeField, value *configpb.SensorConfig) {
			changes = append(changes, configcompose.DesiredChange{SensorID: &id, Field: field, Value: value})
		}

		if name := cfg.GetName(); name != "" && name != current.GetName() {
			if strings.TrimSpace(name) == "" {
				return nil, invalid(RefusalNameInvalid, "name must not be empty")
			}
			add(configcompose.FieldName, &configpb.SensorConfig{Name: name})
		}

		if cfg.GetI2CAddress() != 0 || len(cfg.GetMuxPath()) > 0 {
			var mux *configpb.MuxHop
			if len(cfg.GetMuxPath()) > 0 {
				mux = cfg.GetMuxPath()[0]
			}
			if _, err := validWiring(cfg.GetI2CAddress(), mux); err != nil {
				return nil, err
			}
			chip := cfg.GetChipType()
			if chip == 0 {
				chip = current.GetChipType()
			}
			wanted := &configpb.SensorConfig{
				I2CAddress: cfg.GetI2CAddress(), MuxPath: cfg.GetMuxPath(),
				ChipType: chip, SensorType: current.GetSensorType(),
			}
			if !samePosition(wanted, current) || chip != current.GetChipType() {
				add(configcompose.FieldWiring, wanted)
			}
		}

		if cfg.Enabled != nil && cfg.GetEnabled() != (current.Enabled == nil || current.GetEnabled()) {
			add(configcompose.FieldEnabled, &configpb.SensorConfig{Enabled: cfg.Enabled})
		}
		if ms := cfg.GetPollIntervalMs(); ms != 0 && ms != current.GetPollIntervalMs() {
			add(configcompose.FieldPollInterval, &configpb.SensorConfig{PollIntervalMs: ms})
		}
	}
	return changes, nil
}
