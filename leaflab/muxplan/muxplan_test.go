package muxplan

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/boards"
)

func elegooWiring(t *testing.T) []boards.WiringEntry {
	t.Helper()
	cat, err := boards.Default()
	require.NoError(t, err)
	desc, err := cat.GetBoardDescription(boards.BoardType("elegoo_esp32"))
	require.NoError(t, err)
	require.NotEmpty(t, desc.Wiring)
	return desc.Wiring
}

// wiringWithoutMux keeps the board's sensor wiring but drops the multiplexer
// entry, standing in for a board that offers no multiplexer wiring.
func wiringWithoutMux(wiring []boards.WiringEntry) []boards.WiringEntry {
	out := make([]boards.WiringEntry, 0, len(wiring))
	for _, entry := range wiring {
		if entry.Part != boards.MuxPart {
			out = append(out, entry)
		}
	}
	return out
}

func wiringEntryNamed(t *testing.T, wiring []boards.WiringEntry, part string) boards.WiringEntry {
	t.Helper()
	for _, entry := range wiring {
		if entry.Part == part {
			return entry
		}
	}
	t.Fatalf("no wiring entry for %s", part)
	return boards.WiringEntry{}
}

func ptrAddr(addr uint32) *uint32 { return &addr }

func muxGroup(path []MuxHop) int {
	if len(path) == 0 {
		return 0
	}
	return int(path[len(path)-1].MuxChannel) + 1
}

func isRetiredState(s Sensor) bool {
	return strings.EqualFold(strings.TrimSpace(s.State), "retired")
}

// assertPlanKeepsReachableAddressesDistinct checks the acceptance invariant:
// settled sensors (moved ones at their new place) and placements never share
// an address when they are reachable together, and never use the multiplexer's
// own address. Every placement names its position consistently with its path.
func assertPlanKeepsReachableAddressesDistinct(t *testing.T, current []Sensor, layout Layout) {
	t.Helper()
	type placed struct {
		label string
		addr  uint32
		group int
	}

	retired := map[int64]bool{}
	for _, r := range layout.Retired {
		retired[r.SensorID] = true
	}
	movedGroup := map[int64]int{}
	for _, m := range layout.Moved {
		movedGroup[m.SensorID] = muxGroup(m.To)
	}

	muxAddress := uint32(0)
	if layout.Mux != nil {
		muxAddress = layout.Mux.Address
	}

	// Sensors that already share one address at one position are measurements
	// of the same chip and stay one node; a new placement is always its own.
	var all []placed
	chipNodes := map[string]int{}
	for _, s := range current {
		if retired[s.SensorID] || isRetiredState(s) || s.I2CAddress == nil || *s.I2CAddress == 0 {
			continue
		}
		group := muxGroup(s.MuxPath)
		if g, ok := movedGroup[s.SensorID]; ok {
			group = g
		}
		key := fmt.Sprintf("%d@%d", *s.I2CAddress, group)
		if idx, ok := chipNodes[key]; ok {
			all[idx].label += " + " + s.Name
			continue
		}
		chipNodes[key] = len(all)
		all = append(all, placed{label: "sensor " + s.Name, addr: *s.I2CAddress, group: group})
	}
	for _, p := range layout.Placements {
		group := muxGroup(p.MuxPath)
		all = append(all, placed{label: "placement " + p.Part, addr: p.I2CAddress, group: group})

		assert.Equal(t, positionName(group), p.Position, "%s position must name where it connects", p.Part)
		if group == 0 {
			assert.Empty(t, p.MuxPath, "%s on the main bus has no multiplexer path", p.Part)
			continue
		}
		require.NotNil(t, layout.Mux, "%s is on a channel, so the plan must name the multiplexer", p.Part)
		require.Len(t, p.MuxPath, 1, "%s path", p.Part)
		assert.Equal(t, layout.Mux.Address, p.MuxPath[0].MuxAddress, "%s multiplexer address", p.Part)
		assert.Equal(t, uint32(group-1), p.MuxPath[0].MuxChannel, "%s multiplexer channel", p.Part)
	}

	if layout.Mux != nil && layout.Mux.Address != 0 {
		assert.Equal(t, formatAddress(layout.Mux.Address), layout.Mux.AddressHex,
			"multiplexer address hex must match the address")
		for _, p := range all {
			if p.addr == 0 {
				continue
			}
			assert.NotEqual(t, muxAddress, p.addr,
				"%s must not use the multiplexer's own address", p.label)
		}
	}

	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[i].addr == 0 || all[i].addr != all[j].addr {
				continue
			}
			reachableTogether := all[i].group == 0 || all[j].group == 0 || all[i].group == all[j].group
			if reachableTogether {
				t.Errorf("%s (%s, group %d) and %s (%s, group %d) share address %s while reachable together",
					all[i].label, formatAddress(all[i].addr), all[i].group,
					all[j].label, formatAddress(all[j].addr), all[j].group, formatAddress(all[i].addr))
			}
		}
	}
}

func TestPlanPlacesRequestedPartsAroundCurrentConfigurationOnMux(t *testing.T) {
	wiring := elegooWiring(t)
	muxEntry := wiringEntryNamed(t, wiring, boards.MuxPart)
	current := []Sensor{
		{SensorID: 1, Name: "air", ChipType: "sht3x", I2CAddress: ptrAddr(0x44),
			MuxPath: []MuxHop{{MuxAddress: 0x70, MuxChannel: 0}}},
		{SensorID: 2, Name: "light", ChipType: "bh1750", I2CAddress: ptrAddr(0x23),
			MuxPath: []MuxHop{{MuxAddress: 0x70, MuxChannel: 1}}},
	}
	requested := []RequestedPart{{Part: "SHT31-D"}, {Part: "BH1750"}, {Part: "CCS811"}}

	layout, err := Plan(current, requested, wiring)
	require.NoError(t, err)
	assertPlanKeepsReachableAddressesDistinct(t, current, layout)

	require.NotNil(t, layout.Mux)
	assert.Equal(t, uint32(0x70), layout.Mux.Address)
	assert.Equal(t, "0x70", layout.Mux.AddressHex)
	require.NotNil(t, layout.Mux.Wiring, "the plan must include the multiplexer's connections")
	assert.Equal(t, boards.MuxPart, layout.Mux.Wiring.Part)
	assert.GreaterOrEqual(t, len(layout.Mux.Wiring.ChipSpecificPins), 8,
		"the multiplexer wiring must list every channel to connect")

	assert.Equal(t, muxEntry.UnplugFirst, layout.UnplugFirst)
	assert.Contains(t, strings.ToLower(layout.UnplugFirst), "unplug")

	require.Len(t, layout.Placements, 3)
	sht := layout.Placements[0]
	assert.Equal(t, "SHT31-D", sht.Part)
	assert.Equal(t, "SHT3x", sht.ChipType)
	assert.Equal(t, uint32(0x44), sht.I2CAddress)
	assert.Equal(t, "0x44", sht.I2CAddressHex)
	require.NotNil(t, sht.Wiring)
	assert.NotEmpty(t, sht.Wiring.Pins)
	assert.Empty(t, sht.WiringAnswer)
	assert.Greater(t, muxGroup(sht.MuxPath), 0, "a part wired through the mux must name a channel")
	assert.NotEqual(t, "channel 0", sht.Position, "channel 0 already has a sensor at 0x44")

	bh := layout.Placements[1]
	assert.Equal(t, "BH1750", bh.Part)
	assert.Equal(t, uint32(0x23), bh.I2CAddress)
	assert.NotEqual(t, "channel 1", bh.Position, "channel 1 already has a sensor at 0x23")

	ccs := layout.Placements[2]
	assert.Equal(t, "CCS811", ccs.ChipType)
	assert.Equal(t, "0x5A", ccs.I2CAddressHex)

	assert.Empty(t, layout.Moved)
	assert.Empty(t, layout.Retired)
}

func TestPlanMovesEverySensorOnOneRootChipTogetherAndNamesHistory(t *testing.T) {
	wiring := elegooWiring(t)
	current := []Sensor{
		{SensorID: 10, Name: "temp", ChipType: "bh1750", I2CAddress: ptrAddr(0x23)},
		{SensorID: 11, Name: "humid", ChipType: "bh1750", I2CAddress: ptrAddr(0x23)},
	}
	requested := []RequestedPart{{Part: "BH1750", I2CAddress: ptrAddr(0x23)}}

	layout, err := Plan(current, requested, wiring)
	require.NoError(t, err)
	assertPlanKeepsReachableAddressesDistinct(t, current, layout)

	require.Len(t, layout.Moved, 2, "both sensors on the root-bus chip must move together")
	var movedIDs []int64
	for _, m := range layout.Moved {
		movedIDs = append(movedIDs, m.SensorID)
		assert.Equal(t, "main bus", m.FromPosition)
		assert.Equal(t, layout.Moved[0].ToPosition, m.ToPosition)
		assert.NotEqual(t, "main bus", m.ToPosition)
		assert.Equal(t, m.ToPosition, positionName(muxGroup(m.To)))
		assert.Equal(t, uint32(0x70), m.To[0].MuxAddress)
		assert.NotEmpty(t, m.HistoryNote)
		lowerNote := strings.ToLower(m.HistoryNote)
		assert.Contains(t, lowerNote, "reading")
		assert.Contains(t, lowerNote, "same sensor")
	}
	assert.ElementsMatch(t, []int64{10, 11}, movedIDs)

	require.Len(t, layout.Placements, 1)
	assert.Equal(t, uint32(0x23), layout.Placements[0].I2CAddress)
	assert.NotEqual(t, layout.Moved[0].ToPosition, layout.Placements[0].Position,
		"the new part must not share the channel the moved chip went to")
}

func TestPlanRetiresQuietSensorAndNamesHistory(t *testing.T) {
	for _, tc := range []struct {
		name  string
		quiet func(*Sensor)
	}{
		{name: "disabled", quiet: func(s *Sensor) { s.Disabled = true }},
		{name: "inactive", quiet: func(s *Sensor) { s.State = "inactive" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wiring := elegooWiring(t)
			current := make([]Sensor, 0, 8)
			for ch := uint32(0); ch < 8; ch++ {
				s := Sensor{
					SensorID:   int64(20 + ch),
					Name:       fmt.Sprintf("sensor-%d", ch),
					ChipType:   "bh1750",
					I2CAddress: ptrAddr(0x23),
					MuxPath:    []MuxHop{{MuxAddress: 0x70, MuxChannel: ch}},
				}
				if ch == 0 {
					tc.quiet(&s)
				}
				current = append(current, s)
			}

			layout, err := Plan(current, []RequestedPart{{Part: "BH1750", I2CAddress: ptrAddr(0x23)}}, wiring)
			require.NoError(t, err)
			assertPlanKeepsReachableAddressesDistinct(t, current, layout)

			require.Len(t, layout.Retired, 1)
			assert.Equal(t, int64(20), layout.Retired[0].SensorID)
			assert.Equal(t, "sensor-0", layout.Retired[0].Name)
			lowerNote := strings.ToLower(layout.Retired[0].HistoryNote)
			assert.Contains(t, lowerNote, "reading")
			assert.Contains(t, lowerNote, "name")
			assert.Contains(t, lowerNote, "retire")

			require.Len(t, layout.Placements, 1)
			assert.Equal(t, "channel 0", layout.Placements[0].Position)
			assert.Equal(t, uint32(0x23), layout.Placements[0].I2CAddress)
			assert.Empty(t, layout.Moved)
		})
	}
}

func TestPlanCannotFitSaysWhy(t *testing.T) {
	t.Run("every position has an active sensor at the fixed address", func(t *testing.T) {
		wiring := elegooWiring(t)
		current := make([]Sensor, 0, 8)
		for ch := uint32(0); ch < 8; ch++ {
			current = append(current, Sensor{
				SensorID: int64(100 + ch), Name: fmt.Sprintf("sensor-%d", ch),
				I2CAddress: ptrAddr(0x23),
				MuxPath:    []MuxHop{{MuxAddress: 0x70, MuxChannel: ch}},
			})
		}
		layout, err := Plan(current, []RequestedPart{{Part: "BH1750", I2CAddress: ptrAddr(0x23)}}, wiring)
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrCannotFit))
		var cannotFit *CannotFitError
		require.ErrorAs(t, err, &cannotFit)
		assert.Contains(t, cannotFit.Reason, "BH1750")
		assert.Contains(t, cannotFit.Reason, "0x23")
		assert.Contains(t, strings.ToLower(cannotFit.Reason), "retire")
		assert.Nil(t, layout.Mux)
		assert.Empty(t, layout.Placements)
	})

	t.Run("part address is the multiplexer's own address", func(t *testing.T) {
		wiring := elegooWiring(t)
		layout, err := Plan(nil, []RequestedPart{{Part: "TCA9548A", I2CAddress: ptrAddr(0x70)}}, wiring)
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrCannotFit))
		var cannotFit *CannotFitError
		require.ErrorAs(t, err, &cannotFit)
		assert.Contains(t, strings.ToLower(cannotFit.Reason), "multiplexer")
		assert.Contains(t, cannotFit.Reason, "0x70")
		assert.Empty(t, layout.Placements)
	})

	t.Run("full board with no spare sensor to retire", func(t *testing.T) {
		wiring := elegooWiring(t)
		current := make([]Sensor, 0, maxBoardSensors)
		for i := 0; i < maxBoardSensors; i++ {
			current = append(current, Sensor{
				SensorID: int64(200 + i), Name: fmt.Sprintf("sensor-%d", i),
				I2CAddress: ptrAddr(uint32(0x10 + i)),
			})
		}
		layout, err := Plan(current, []RequestedPart{{Part: "SHT31-D"}}, wiring)
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrCannotFit))
		var cannotFit *CannotFitError
		require.ErrorAs(t, err, &cannotFit)
		assert.Contains(t, cannotFit.Reason, "16")
		assert.Contains(t, strings.ToLower(cannotFit.Reason), "spare")
		assert.Empty(t, layout.Placements)
	})

	t.Run("full board retires a quiet sensor for capacity", func(t *testing.T) {
		wiring := elegooWiring(t)
		current := make([]Sensor, 0, maxBoardSensors)
		for i := 0; i < maxBoardSensors; i++ {
			s := Sensor{
				SensorID: int64(300 + i), Name: fmt.Sprintf("sensor-%d", i),
				I2CAddress: ptrAddr(uint32(0x10 + i)),
			}
			if i == 0 {
				s.Disabled = true
			}
			current = append(current, s)
		}
		layout, err := Plan(current, []RequestedPart{{Part: "SHT31-D"}}, wiring)
		require.NoError(t, err)
		assertPlanKeepsReachableAddressesDistinct(t, current, layout)
		require.Len(t, layout.Retired, 1)
		assert.Equal(t, int64(300), layout.Retired[0].SensorID)
		assert.Contains(t, strings.ToLower(layout.Retired[0].HistoryNote), "reading")
		require.Len(t, layout.Placements, 1)
		assert.Equal(t, uint32(0x44), layout.Placements[0].I2CAddress)
	})
}

func TestPlanChoosesAnotherAddressOrChannelToAvoidClash(t *testing.T) {
	t.Run("root-bus sensor blocks the address on every channel", func(t *testing.T) {
		wiring := elegooWiring(t)
		current := []Sensor{
			{SensorID: 1, Name: "air", I2CAddress: ptrAddr(0x44)},
		}
		layout, err := Plan(current, []RequestedPart{{Part: "SHT31-D"}}, wiring)
		require.NoError(t, err)
		assertPlanKeepsReachableAddressesDistinct(t, current, layout)

		require.Len(t, layout.Placements, 1)
		p := layout.Placements[0]
		assert.Equal(t, uint32(0x45), p.I2CAddress, "must move to the other address, never share the root bus address")
		assert.Equal(t, "0x45", p.I2CAddressHex)
		assert.NotEqual(t, "main bus", p.Position)
		assert.Empty(t, layout.Moved, "an alternate address avoids moving the existing sensor")
		assert.NotEmpty(t, layout.Notes)
		assert.Contains(t, strings.Join(layout.Notes, " "), "0x45")
	})

	t.Run("all channels use the default address so the part uses its alternate", func(t *testing.T) {
		wiring := elegooWiring(t)
		current := make([]Sensor, 0, 8)
		for ch := uint32(0); ch < 8; ch++ {
			current = append(current, Sensor{
				SensorID: int64(400 + ch), Name: fmt.Sprintf("light-%d", ch),
				I2CAddress: ptrAddr(0x23),
				MuxPath:    []MuxHop{{MuxAddress: 0x70, MuxChannel: ch}},
			})
		}
		layout, err := Plan(current, []RequestedPart{{Part: "BH1750"}}, wiring)
		require.NoError(t, err)
		assertPlanKeepsReachableAddressesDistinct(t, current, layout)

		require.Len(t, layout.Placements, 1)
		p := layout.Placements[0]
		assert.Equal(t, uint32(0x5C), p.I2CAddress)
		assert.Equal(t, "0x5C", p.I2CAddressHex)
		assert.Equal(t, "channel 0", p.Position)
		assert.NotEmpty(t, layout.Notes)
		assert.Contains(t, strings.Join(layout.Notes, " "), "0x5C")
		assert.Empty(t, layout.Retired)
	})
}

func TestPlanWithoutMultiplexerPlacesPartsOnMainBus(t *testing.T) {
	current := []Sensor{
		{SensorID: 1, Name: "air", I2CAddress: ptrAddr(0x44)},
	}
	requested := []RequestedPart{{Part: "SHT31-D"}, {Part: "BH1750"}, {Part: "BH1750"}}

	wiring := wiringWithoutMux(elegooWiring(t))
	layout, err := Plan(current, requested, wiring)
	require.NoError(t, err)
	assertPlanKeepsReachableAddressesDistinct(t, current, layout)

	assert.Nil(t, layout.Mux, "no multiplexer wiring means no multiplexer in the plan")
	assert.Contains(t, strings.ToLower(layout.UnplugFirst), "unplug")
	require.Len(t, layout.Placements, 3)
	wantAddrs := []uint32{0x45, 0x23, 0x5C}
	for i, p := range layout.Placements {
		assert.Equal(t, "main bus", p.Position)
		assert.Empty(t, p.MuxPath)
		assert.Equal(t, wantAddrs[i], p.I2CAddress)
	}
}

func TestPlanUsesCurrentMultiplexerAddress(t *testing.T) {
	wiring := elegooWiring(t)
	current := []Sensor{
		{SensorID: 1, Name: "air", I2CAddress: ptrAddr(0x44),
			MuxPath: []MuxHop{{MuxAddress: 0x71, MuxChannel: 3}}},
	}

	layout, err := Plan(current, []RequestedPart{{Part: "BH1750"}}, wiring)
	require.NoError(t, err)
	assertPlanKeepsReachableAddressesDistinct(t, current, layout)
	require.NotNil(t, layout.Mux)
	assert.Equal(t, uint32(0x71), layout.Mux.Address, "the plan must use the multiplexer address already in use")
	assert.Equal(t, "0x71", layout.Mux.AddressHex)
	require.Len(t, layout.Placements, 1)
	assert.Equal(t, uint32(0x71), layout.Placements[0].MuxPath[0].MuxAddress)

	_, err = Plan(current, []RequestedPart{{Part: "TCA9548A", I2CAddress: ptrAddr(0x71)}}, wiring)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrCannotFit))
	var cannotFit *CannotFitError
	require.ErrorAs(t, err, &cannotFit)
	assert.Contains(t, cannotFit.Reason, "0x71")
}

func TestPlanRetiredSensorOnBoardDoesNotBlock(t *testing.T) {
	wiring := elegooWiring(t)
	current := []Sensor{
		{SensorID: 30, Name: "old air", I2CAddress: ptrAddr(0x44), State: "retired",
			MuxPath: []MuxHop{{MuxAddress: 0x70, MuxChannel: 0}}},
		{SensorID: 31, Name: "temp", I2CAddress: ptrAddr(0x44),
			MuxPath: []MuxHop{{MuxAddress: 0x70, MuxChannel: 1}}},
	}

	layout, err := Plan(current, []RequestedPart{{Part: "SHT31-D"}}, wiring)
	require.NoError(t, err)
	assertPlanKeepsReachableAddressesDistinct(t, current, layout)

	require.Len(t, layout.Placements, 1)
	assert.Equal(t, uint32(0x44), layout.Placements[0].I2CAddress)
	assert.Equal(t, "channel 0", layout.Placements[0].Position, "a retired sensor frees its channel")
	assert.Empty(t, layout.Retired, "an already retired sensor is not retired again")
}

func TestPlanUnknownPartGetsNoPinAssignments(t *testing.T) {
	wiring := elegooWiring(t)

	layout, err := Plan(nil, []RequestedPart{{Part: "Mystery Sensor"}}, wiring)
	require.NoError(t, err)
	require.Len(t, layout.Placements, 1)
	p := layout.Placements[0]
	assert.Equal(t, "Mystery Sensor", p.Part)
	assert.Nil(t, p.Wiring, "a part with no wiring entry must get no pin assignments")
	assert.Equal(t, boards.NoWiringAnswer, p.WiringAnswer)
	assert.Contains(t, strings.ToLower(p.WiringAnswer), "no wiring")
	assert.Zero(t, p.I2CAddress, "an unknown part must not be given an address")
	assert.NotEmpty(t, layout.Notes)
	assert.Contains(t, strings.ToLower(strings.Join(layout.Notes, " ")), "no wiring")

	raw, err := json.Marshal(p)
	require.NoError(t, err)
	lower := strings.ToLower(string(raw))
	assert.NotContains(t, lower, `"pins"`)
	assert.NotContains(t, lower, "gpio")

	known, err := Plan(nil, []RequestedPart{{Part: "SHT31-D"}}, wiring)
	require.NoError(t, err)
	require.Len(t, known.Placements, 1)
	require.NotNil(t, known.Placements[0].Wiring)
	assert.NotEmpty(t, known.Placements[0].Wiring.Pins)
	assert.Empty(t, known.Placements[0].WiringAnswer)
}

func TestPlanMatchesPartAliasesAndSpelling(t *testing.T) {
	wiring := elegooWiring(t)
	for _, tc := range []struct {
		part       string
		wantChip   string
		wantAddr   uint32
		wantWiring string
	}{
		{part: "SHT31-D", wantChip: "SHT3x", wantAddr: 0x44, wantWiring: "SHT3x"},
		{part: "sht31 d", wantChip: "SHT3x", wantAddr: 0x44, wantWiring: "SHT3x"},
		{part: "GY-SHT31-D", wantChip: "SHT3x", wantAddr: 0x44, wantWiring: "SHT3x"},
		{part: "GY-302", wantChip: "BH1750", wantAddr: 0x23, wantWiring: "BH1750"},
		{part: "CJMCU-811", wantChip: "CCS811", wantAddr: 0x5A, wantWiring: "CCS811"},
	} {
		t.Run(tc.part, func(t *testing.T) {
			layout, err := Plan(nil, []RequestedPart{{Part: tc.part}}, wiring)
			require.NoError(t, err)
			require.Len(t, layout.Placements, 1)
			p := layout.Placements[0]
			assert.Equal(t, tc.part, p.Part)
			assert.Equal(t, tc.wantChip, p.ChipType)
			assert.Equal(t, tc.wantAddr, p.I2CAddress)
			require.NotNil(t, p.Wiring)
			assert.Equal(t, tc.wantWiring, p.Wiring.Part)
			assert.Contains(t, strconv.Itoa(int(tc.wantAddr)), strconv.Itoa(int(p.I2CAddress)))
		})
	}
}
