// Package muxplan plans how to wire requested sensors through a board's
// multiplexer around the board's current configuration, with no two sensors
// reachable together sharing an I2C address.
package muxplan

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/whale-net/everything/leaflab/boards"
)

// MuxHop is one multiplexer position: the multiplexer's I2C address and the
// channel its sensor is plugged into.
type MuxHop struct {
	MuxAddress uint32 `json:"mux_address"`
	MuxChannel uint32 `json:"mux_channel"`
}

// Sensor is one sensor in the board's current configuration.
type Sensor struct {
	SensorID   int64    `json:"sensor_id"`
	Name       string   `json:"name"`
	ChipType   string   `json:"chip_type,omitempty"`
	I2CAddress *uint32  `json:"i2c_address,omitempty"`
	MuxPath    []MuxHop `json:"mux_path,omitempty"`
	State      string   `json:"state,omitempty"`
	Disabled   bool     `json:"disabled,omitempty"`
}

// RequestedPart is one part the user wants to add.
type RequestedPart struct {
	Part       string  `json:"part"`
	ChipType   string  `json:"chip_type,omitempty"`
	I2CAddress *uint32 `json:"i2c_address,omitempty"`
}

// Mux is the multiplexer's address and wiring connections used by the plan.
type Mux struct {
	Address    uint32              `json:"address"`
	AddressHex string              `json:"address_hex"`
	Wiring     *boards.WiringEntry `json:"wiring,omitempty"`
}

// Placement is where one requested part connects and the mux position to
// configure for it.
type Placement struct {
	Part          string              `json:"part"`
	ChipType      string              `json:"chip_type,omitempty"`
	I2CAddress    uint32              `json:"i2c_address"`
	I2CAddressHex string              `json:"i2c_address_hex"`
	MuxPath       []MuxHop            `json:"mux_path,omitempty"`
	Position      string              `json:"position" jsonschema:"main bus or channel N"`
	Wiring        *boards.WiringEntry `json:"wiring,omitempty"`
	WiringAnswer  string              `json:"wiring_answer,omitempty"`
}

// MovedSensor is an existing sensor the plan moves to a new mux position.
type MovedSensor struct {
	SensorID     int64    `json:"sensor_id"`
	Name         string   `json:"name"`
	From         []MuxHop `json:"from,omitempty"`
	To           []MuxHop `json:"to,omitempty"`
	FromPosition string   `json:"from_position"`
	ToPosition   string   `json:"to_position"`
	HistoryNote  string   `json:"history_note"`
}

// RetiredSensor is an existing sensor the plan retires to make room.
type RetiredSensor struct {
	SensorID    int64  `json:"sensor_id"`
	Name        string `json:"name"`
	HistoryNote string `json:"history_note"`
}

// Layout is the plan for the multiplexer and requested parts.
type Layout struct {
	Mux         *Mux            `json:"mux,omitempty"`
	UnplugFirst string          `json:"unplug_first"`
	Placements  []Placement     `json:"placements"`
	Moved       []MovedSensor   `json:"moved,omitempty"`
	Retired     []RetiredSensor `json:"retired,omitempty"`
	Notes       []string        `json:"notes,omitempty"`
}

// ErrCannotFit reports that the requested set cannot be fitted around the
// board's current configuration.
var ErrCannotFit = errors.New("cannot fit requested parts on this board")

// CannotFitError names why the requested set cannot be fitted.
type CannotFitError struct {
	Reason string
}

func (e *CannotFitError) Error() string {
	return fmt.Sprintf("cannot fit requested parts: %s", e.Reason)
}

// Is lets errors.Is(err, ErrCannotFit) match.
func (e *CannotFitError) Is(target error) bool {
	return target == ErrCannotFit
}

// maxBoardSensors is the most sensors a board's config can carry; the same
// limit leaflab's change validation enforces.
const maxBoardSensors = 16

// defaultMuxAddress and defaultMuxChannels are the TCA9548A's defaults when
// its wiring entry names no address or channel pins.
const (
	defaultMuxAddress  uint32 = 0x70
	defaultMuxChannels        = 8
)

const defaultUnplugFirst = "Unplug the board's USB cable before you connect, move or disconnect any wire."

// Moving a sensor rewires the same sensor: readings stay with it, and earlier
// readings keep the location they were taken in.
const movedHistoryNote = "Its readings stay with the same sensor. Readings taken before the move keep the location they were taken in, and new readings follow the new wiring."

// Retiring keeps a sensor's readings and frees its name and wiring position;
// adding a sensor with the same name again ends the retirement.
const retiredHistoryNote = "Its readings are kept. Retiring frees its name and wiring position; adding a sensor with the same name again ends the retirement."

var (
	hexAddressPattern = regexp.MustCompile(`0[xX][0-9a-fA-F]+`)
	channelPattern    = regexp.MustCompile(`(?i)channel\s+(\d+)`)
)

// Plan plans multiplexer wiring around current for the requested parts using
// the board's wiring entries. Existing sensors are moved or retired only when
// named in the returned plan, with what happens to their reading history.
func Plan(current []Sensor, requested []RequestedPart, wiring []boards.WiringEntry) (Layout, error) {
	muxEntry, hasMux := findWiring(wiring, boards.MuxPart)
	currentMux := firstCurrentMux(current)
	if currentMux != 0 {
		hasMux = true
	}

	p := &planner{
		current:      current,
		channels:     defaultMuxChannels,
		muxAddress:   defaultMuxAddress,
		groups:       make([]int, len(current)),
		stateRetired: make([]bool, len(current)),
		retired:      map[int]bool{},
		placements:   make([]Placement, 0, len(requested)),
		movedIdx:     map[int]bool{},
	}
	if currentMux != 0 {
		p.muxAddress = currentMux
	} else if hasMux {
		if addrs := hexAddresses(muxEntry.I2CAddress); len(addrs) > 0 {
			p.muxAddress = addrs[0]
		}
	}
	if hasMux {
		if n := channelCount(muxEntry); n > 0 {
			p.channels = n
		}
	} else {
		p.channels = 0
		p.muxAddress = 0
	}

	for i, s := range current {
		if isSensorRetired(s) {
			p.stateRetired[i] = true
			p.retired[i] = true
			continue
		}
		p.groups[i] = p.sensorGroup(s)
	}

	var notes []string
	for _, part := range requested {
		entry, found := findWiring(wiring, part.Part)
		addresses := partAddresses(part, entry, found)

		// Prefer leaving existing sensors where they are: an alternate
		// address first, then moving a main-bus chip, then retiring a quiet one.
		strategies := []func(uint32) (int, bool){p.directPlace, p.moveRootChipAndPlace, p.retireAndPlace}
		placed := false
		var chosenAddr uint32
		var chosenGroup int
		for _, strategy := range strategies {
			for _, addr := range addresses {
				if addr != 0 && addr == p.muxAddress {
					continue
				}
				if g, ok := strategy(addr); ok {
					chosenAddr, chosenGroup = addr, g
					placed = true
					break
				}
			}
			if placed {
				break
			}
		}
		if placed {
			p.addPlacement(part, entry, found, chosenAddr, chosenGroup)
			last := p.placements[len(p.placements)-1]
			if !found {
				notes = append(notes, fmt.Sprintf("LeafLab has no wiring for %s, so no pins are assigned; its address could not be checked.", part.Part))
			} else if len(addresses) > 0 && last.I2CAddress != 0 && addresses[0] != last.I2CAddress {
				notes = append(notes, fmt.Sprintf("%s is set to address %s so that no two sensors reachable together share an address.", part.Part, last.I2CAddressHex))
			}
			continue
		}
		return Layout{}, cannotFitFor(part, addresses, p.muxAddress)
	}

	if err := p.retireForCapacity(len(requested)); err != nil {
		return Layout{}, err
	}

	var mux *Mux
	if hasMux {
		mux = &Mux{Address: p.muxAddress, AddressHex: formatAddress(p.muxAddress)}
		if muxEntry.Part != "" {
			muxCopy := muxEntry
			mux.Wiring = &muxCopy
		}
	}

	unplug := defaultUnplugFirst
	if hasMux && strings.TrimSpace(muxEntry.UnplugFirst) != "" {
		unplug = muxEntry.UnplugFirst
	} else {
		for _, part := range requested {
			if entry, ok := findWiring(wiring, part.Part); ok && strings.TrimSpace(entry.UnplugFirst) != "" {
				unplug = entry.UnplugFirst
				break
			}
		}
	}

	return Layout{
		Mux:         mux,
		UnplugFirst: unplug,
		Placements:  p.placements,
		Moved:       p.moved,
		Retired:     p.retiredList,
		Notes:       dedupeStrings(notes),
	}, nil
}

type planner struct {
	current      []Sensor
	muxAddress   uint32
	channels     int
	groups       []int
	stateRetired []bool
	retired      map[int]bool
	movedIdx     map[int]bool
	placements   []Placement
	newAddrs     []placedAddress
	moved        []MovedSensor
	retiredList  []RetiredSensor
}

type placedAddress struct {
	address uint32
	group   int
}

func (p *planner) sensorGroup(s Sensor) int {
	if len(s.MuxPath) == 0 {
		return 0
	}
	hop := s.MuxPath[len(s.MuxPath)-1]
	for _, h := range s.MuxPath {
		if h.MuxAddress == p.muxAddress {
			hop = h
			break
		}
	}
	return int(hop.MuxChannel) + 1
}

func (p *planner) addressUsedInGroup(group int, addr uint32) bool {
	if addr == 0 {
		return false
	}
	for i, s := range p.current {
		if p.retired[i] || p.groups[i] != group {
			continue
		}
		if s.I2CAddress != nil && *s.I2CAddress == addr {
			return true
		}
	}
	for _, n := range p.newAddrs {
		if n.group == group && n.address == addr {
			return true
		}
	}
	return false
}

func (p *planner) canPlace(group int, addr uint32) bool {
	if addr == 0 {
		return true
	}
	if addr == p.muxAddress {
		return false
	}
	if p.addressUsedInGroup(0, addr) {
		return false
	}
	if group == 0 {
		for g := 1; g <= p.channels; g++ {
			if p.addressUsedInGroup(g, addr) {
				return false
			}
		}
		return true
	}
	return !p.addressUsedInGroup(group, addr)
}

// directPlace picks the least occupied channel that can take addr, or the main
// bus when the mux has no channels. Ties go to the lowest channel.
func (p *planner) directPlace(addr uint32) (int, bool) {
	best := -1
	bestCount := 0
	for g := 1; g <= p.channels; g++ {
		if !p.canPlace(g, addr) {
			continue
		}
		count := p.groupCount(g)
		if best == -1 || count < bestCount {
			best, bestCount = g, count
		}
	}
	if best != -1 {
		return best, true
	}
	if p.canPlace(0, addr) {
		return 0, true
	}
	return 0, false
}

func (p *planner) groupCount(group int) int {
	count := 0
	for i := range p.current {
		if !p.retired[i] && p.groups[i] == group {
			count++
		}
	}
	for _, n := range p.newAddrs {
		if n.group == group {
			count++
		}
	}
	return count
}

// moveRootChipAndPlace moves a chip on the main bus onto a channel so its
// address is free for a new sensor on another channel. A rewire moves every
// sensor on that chip together.
func (p *planner) moveRootChipAndPlace(addr uint32) (int, bool) {
	if addr == 0 || addr == p.muxAddress || p.channels == 0 {
		return 0, false
	}
	var rootBlockers []int
	for i, s := range p.current {
		if p.retired[i] || p.groups[i] != 0 || s.I2CAddress == nil || *s.I2CAddress != addr {
			continue
		}
		rootBlockers = append(rootBlockers, i)
	}
	if len(rootBlockers) == 0 {
		return 0, false
	}
	var free []int
	for g := 1; g <= p.channels; g++ {
		if p.addressUsedInGroup(g, addr) {
			continue
		}
		free = append(free, g)
	}
	if len(free) < 2 {
		return 0, false
	}
	moveTo := free[0]
	for _, idx := range rootBlockers {
		p.recordMove(idx, moveTo)
	}
	return free[1], true
}

func (p *planner) recordMove(idx, toGroup int) {
	if p.movedIdx[idx] {
		return
	}
	s := p.current[idx]
	fromGroup := p.groups[idx]
	p.groups[idx] = toGroup
	p.movedIdx[idx] = true
	p.moved = append(p.moved, MovedSensor{
		SensorID:     s.SensorID,
		Name:         s.Name,
		From:         cloneMuxPath(s.MuxPath),
		To:           []MuxHop{{MuxAddress: p.muxAddress, MuxChannel: uint32(toGroup - 1)}},
		FromPosition: positionName(fromGroup),
		ToPosition:   positionName(toGroup),
		HistoryNote:  movedHistoryNote,
	})
}

func (p *planner) isQuietIndex(idx int) bool {
	if idx < 0 || idx >= len(p.current) {
		return false
	}
	s := p.current[idx]
	return s.Disabled || strings.EqualFold(strings.TrimSpace(s.State), "inactive")
}

// retireAndPlace retires quiet sensors in the way of addr at one position.
func (p *planner) retireAndPlace(addr uint32) (int, bool) {
	if addr != 0 && addr == p.muxAddress {
		return 0, false
	}
	order := make([]int, 0, p.channels+1)
	for g := 1; g <= p.channels; g++ {
		order = append(order, g)
	}
	order = append(order, 0)
	for _, g := range order {
		blockers, newBlocker := p.blockersAt(g, addr)
		if newBlocker {
			continue
		}
		if len(blockers) == 0 {
			return g, true
		}
		allQuiet := true
		for _, idx := range blockers {
			if !p.isQuietIndex(idx) {
				allQuiet = false
				break
			}
		}
		if !allQuiet {
			continue
		}
		for _, idx := range blockers {
			p.retireIndex(idx)
		}
		return g, true
	}
	return 0, false
}

func (p *planner) blockersAt(group int, addr uint32) (blockers []int, newBlocker bool) {
	for i, s := range p.current {
		if p.retired[i] || s.I2CAddress == nil || *s.I2CAddress != addr {
			continue
		}
		g := p.groups[i]
		if g == 0 || group == 0 || g == group {
			blockers = append(blockers, i)
		}
	}
	for _, n := range p.newAddrs {
		if n.address != addr {
			continue
		}
		if n.group == 0 || group == 0 || n.group == group {
			newBlocker = true
		}
	}
	return blockers, newBlocker
}

func (p *planner) retireIndex(idx int) {
	if idx < 0 || idx >= len(p.current) || p.retired[idx] || p.stateRetired[idx] {
		return
	}
	s := p.current[idx]
	p.retired[idx] = true
	if p.movedIdx[idx] {
		p.moved = slicesDeleteMoved(p.moved, s.SensorID)
		delete(p.movedIdx, idx)
	}
	p.retiredList = append(p.retiredList, RetiredSensor{
		SensorID:    s.SensorID,
		Name:        s.Name,
		HistoryNote: retiredHistoryNote,
	})
}

func (p *planner) retireForCapacity(requestedCount int) error {
	live := 0
	for i := range p.current {
		if !p.retired[i] {
			live++
		}
	}
	need := live + requestedCount - maxBoardSensors
	if need <= 0 {
		return nil
	}
	for _, preferMoved := range []bool{false, true} {
		for i := range p.current {
			if need == 0 {
				break
			}
			if p.retired[i] || !p.isQuietIndex(i) || p.movedIdx[i] != preferMoved {
				continue
			}
			p.retireIndex(i)
			need--
		}
	}
	if need > 0 {
		return &CannotFitError{Reason: fmt.Sprintf("a board takes at most %d sensors and %d are already set with no spare sensor to retire", maxBoardSensors, maxBoardSensors)}
	}
	return nil
}

func (p *planner) addPlacement(part RequestedPart, entry boards.WiringEntry, found bool, addr uint32, group int) {
	placement := Placement{
		Part:         part.Part,
		ChipType:     part.ChipType,
		I2CAddress:   addr,
		Position:     positionName(group),
		WiringAnswer: "",
	}
	if placement.ChipType == "" && found {
		placement.ChipType = entry.Part
	}
	if addr != 0 {
		placement.I2CAddressHex = formatAddress(addr)
	}
	if group > 0 {
		placement.MuxPath = []MuxHop{{MuxAddress: p.muxAddress, MuxChannel: uint32(group - 1)}}
	}
	if found {
		entryCopy := entry
		placement.Wiring = &entryCopy
	} else {
		placement.WiringAnswer = boards.NoWiringAnswer
	}
	p.placements = append(p.placements, placement)
	if addr != 0 {
		p.newAddrs = append(p.newAddrs, placedAddress{address: addr, group: group})
	}
}

func cannotFitFor(part RequestedPart, addresses []uint32, muxAddress uint32) error {
	if len(addresses) == 1 && addresses[0] == muxAddress && muxAddress != 0 {
		return &CannotFitError{Reason: fmt.Sprintf("%s uses the multiplexer's own address %s", part.Part, formatAddress(muxAddress))}
	}
	if len(addresses) == 0 || (len(addresses) == 1 && addresses[0] == 0) {
		return &CannotFitError{Reason: fmt.Sprintf("no free position for %s: LeafLab could not tell its address and every position conflicts", part.Part)}
	}
	hex := formatAddress(addresses[0])
	if len(addresses) > 1 {
		var parts []string
		for _, a := range addresses {
			parts = append(parts, formatAddress(a))
		}
		hex = strings.Join(parts, " or ")
	}
	return &CannotFitError{Reason: fmt.Sprintf("no free position for %s at %s: every place that could take it already has a sensor reachable together at that address, with none quiet enough to retire", part.Part, hex)}
}

func findWiring(wiring []boards.WiringEntry, part string) (boards.WiringEntry, bool) {
	want := normalizePart(part)
	if want == "" {
		return boards.WiringEntry{}, false
	}
	for _, entry := range wiring {
		if normalizePart(entry.Part) == want {
			return entry, true
		}
		for _, alias := range entry.Aliases {
			if normalizePart(alias) == want {
				return entry, true
			}
		}
	}
	return boards.WiringEntry{}, false
}

func normalizePart(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// partAddresses returns the addresses to try for a part: the one the user
// fixed, or the entry's addresses with the default first.
func partAddresses(part RequestedPart, entry boards.WiringEntry, found bool) []uint32 {
	if part.I2CAddress != nil {
		if *part.I2CAddress == 0 {
			return []uint32{0}
		}
		return []uint32{*part.I2CAddress}
	}
	if !found {
		return []uint32{0}
	}
	addrs := hexAddresses(entry.I2CAddress)
	if len(addrs) == 0 {
		return []uint32{0}
	}
	return addrs
}

func hexAddresses(text string) []uint32 {
	var out []uint32
	seen := map[uint32]bool{}
	for _, raw := range hexAddressPattern.FindAllString(text, -1) {
		v, err := strconv.ParseUint(raw[2:], 16, 32)
		if err != nil {
			continue
		}
		a := uint32(v)
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

func channelCount(entry boards.WiringEntry) int {
	maxChannel := -1
	for _, pin := range entry.ChipSpecificPins {
		for _, m := range channelPattern.FindAllStringSubmatch(pin.BoardPin+" "+pin.SensorPin+" "+pin.Note, -1) {
			v, err := strconv.Atoi(m[1])
			if err == nil && v > maxChannel {
				maxChannel = v
			}
		}
	}
	if maxChannel < 0 {
		return 0
	}
	return maxChannel + 1
}

func firstCurrentMux(current []Sensor) uint32 {
	for _, s := range current {
		if isSensorRetired(s) || len(s.MuxPath) == 0 {
			continue
		}
		return s.MuxPath[0].MuxAddress
	}
	return 0
}

func isSensorRetired(s Sensor) bool {
	return strings.EqualFold(strings.TrimSpace(s.State), "retired")
}

func positionName(group int) string {
	if group == 0 {
		return "main bus"
	}
	return fmt.Sprintf("channel %d", group-1)
}

func formatAddress(addr uint32) string {
	return fmt.Sprintf("0x%02X", addr)
}

func cloneMuxPath(path []MuxHop) []MuxHop {
	if len(path) == 0 {
		return nil
	}
	return append([]MuxHop(nil), path...)
}

func slicesDeleteMoved(list []MovedSensor, sensorID int64) []MovedSensor {
	out := list[:0]
	for _, m := range list {
		if m.SensorID != sensorID {
			out = append(out, m)
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
