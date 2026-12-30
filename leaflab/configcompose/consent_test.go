package configcompose

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
)

func consentBoard(sensors int) ComposeInput {
	var in ComposeInput
	in.Holds = map[int64]HoldState{}
	for i := 1; i <= sensors; i++ {
		in.Inventory = append(in.Inventory, InventorySensor{
			SensorID: int64(i), Name: fmt.Sprintf("s%d", i), I2CAddress: uint32(i),
			SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE,
		})
	}
	return in
}

func push(in ComposeInput, consented []int64, sensors ...*configpb.SensorConfig) Consent {
	return ConflictsNeedingConsent(in, Submission{
		Plan:      func(in ComposeInput) []DesiredChange { return PlanChanges(in, sensors) },
		Push:      sensors,
		Consented: consented,
		Sends:     true,
	})
}

func TestConsent_OverCapacityRetiresOnlyWhatIsNeeded(t *testing.T) {
	in := consentBoard(MaxBoardSensors)
	now := time.Now()
	delivered := now
	in.Holds[1] = HoldState{LastReadingAt: &delivered, BoardLastHeardAt: now}
	added := &configpb.SensorConfig{I2CAddress: 100, Name: "new", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}

	refused := push(in, nil, added)
	assert.True(t, refused.Missing())
	assert.Len(t, refused.Retire, 1)
	assert.Equal(t, NeedCapacity, refused.Retire[0].Need)
	assert.NotEqual(t, int64(1), refused.Retire[0].SensorID)

	ok := push(in, []int64{7}, added)
	assert.False(t, ok.Missing())
	assert.Equal(t, []int64{7}, ok.RetireIDs())
	assert.Len(t, Compose(ok.Input), MaxBoardSensors)
}

func TestConsent_FullBoardOfDeliveringSensors(t *testing.T) {
	in := consentBoard(MaxBoardSensors)
	now := time.Now()
	for i := 1; i <= MaxBoardSensors; i++ {
		in.Holds[int64(i)] = HoldState{LastReadingAt: &now, BoardLastHeardAt: now}
	}
	res := push(in, nil, &configpb.SensorConfig{I2CAddress: 100, Name: "new"})
	assert.True(t, res.Full)
	assert.Empty(t, res.Retire)
}

func TestConsent_UnrelatedChangeNeedsNone(t *testing.T) {
	in := consentBoard(2)
	in.Inventory[1].Name = "s1" // records already clash
	// The later sensor_id is the one sent.
	res := push(in, nil, &configpb.SensorConfig{I2CAddress: 2, PollIntervalMs: 5000})
	assert.Empty(t, res.Retire)
}

func TestConsent_SwappingNamesNeedsNone(t *testing.T) {
	res := push(consentBoard(2), nil,
		&configpb.SensorConfig{I2CAddress: 1, Name: "s2"},
		&configpb.SensorConfig{I2CAddress: 2, Name: "s1"})
	assert.Empty(t, res.Retire)
}

func TestConsent_AddAtAQuietPosition(t *testing.T) {
	res := ConflictsNeedingConsent(consentBoard(1), Submission{
		Plan: func(ComposeInput) []DesiredChange {
			return []DesiredChange{{ChangeID: 1, Field: FieldAdd,
				Value: &configpb.SensorConfig{I2CAddress: 1, Name: "replacement"}}}
		},
		Sends: true,
	})
	assert.Equal(t, []Retirement{{SensorID: 1, Name: "s1", Need: NeedHardware}}, res.Retire)
	assert.Len(t, Compose(res.Input), 1)
	assert.Equal(t, "replacement", Compose(res.Input)[0].GetName())
}

// A full chip pool is freed only by retiring every sensor of one quiet chip.
func TestConsent_FullChipPoolRetiresAWholeQuietChip(t *testing.T) {
	in := ComposeInput{Holds: map[int64]HoldState{}}
	now := time.Now()
	for i := 1; i <= MaxChipsPerType; i++ {
		for j, typ := range []firmwarepb.SensorType{
			firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY,
		} {
			id := int64(10*i + j)
			in.Inventory = append(in.Inventory, InventorySensor{
				SensorID: id, Name: fmt.Sprintf("s%d", id), I2CAddress: uint32(i),
				SensorType: typ, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X,
			})
			if i != 3 {
				in.Holds[id] = HoldState{LastReadingAt: &now, BoardLastHeardAt: now}
			}
		}
	}
	res := push(in, nil, &configpb.SensorConfig{I2CAddress: 100, Name: "new", ChipType: configpb.ChipType_CHIP_TYPE_SHT3X})
	assert.True(t, res.Missing())
	assert.ElementsMatch(t, []int64{30, 31}, res.RetireIDs())
}

// A retired sensor takes with it what was waiting for it or its hardware.
func TestWithSensorRetired(t *testing.T) {
	id := int64(1)
	at := func(address uint32, name string) *configpb.SensorConfig {
		return &configpb.SensorConfig{I2CAddress: address, Name: name}
	}
	in := ComposeInput{
		Inventory:    []InventorySensor{{SensorID: id, Name: "light", I2CAddress: 0x23}},
		LastAccepted: []*configpb.SensorConfig{at(0x23, "light")},
		Changes: []DesiredChange{
			{ChangeID: 1, SensorID: &id, Field: FieldName, Value: &configpb.SensorConfig{Name: "lamp"}},
			{ChangeID: 2, Field: FieldAdd, Value: at(0x23, "other")},
			{ChangeID: 3, Field: FieldAdd, Value: at(0x5c, "kept")},
		},
	}

	out := Compose(WithSensorRetired(in, id))

	if len(out) != 1 || out[0].GetName() != "kept" {
		t.Fatalf("composed %v, want only the unrelated add", out)
	}
	if in.Inventory[0].Retired || len(in.Changes) != 3 {
		t.Fatalf("input was modified: %+v", in)
	}
}
