package sensoringest

// Which stored sensor each sensor of a board report is.

// MuxHop is one step in a cascaded I2C mux chain, ordered outer→inner.
type MuxHop struct {
	MuxAddress uint32 `json:"muxAddress"`
	MuxChannel uint32 `json:"muxChannel"`
}

// HardwareAddress identifies a sensor by its physical wiring.
// MuxPath is empty when the sensor is directly on the root I2C bus.
type HardwareAddress struct {
	I2CAddress uint32
	MuxPath    []MuxHop // ordered outer→inner; nil/empty = no mux
}

// MuxHops returns the mux path as a non-nil slice (safe for json.Marshal).
func (h *HardwareAddress) MuxHops() []MuxHop {
	if h == nil || len(h.MuxPath) == 0 {
		return []MuxHop{}
	}
	return h.MuxPath
}

// ReportedSensor is one sensor of a board's manifest.
type ReportedSensor struct {
	SensorTypeID int64
	Name         string
	Unit         string
	ChipModel    string           // "" = not reported
	HW           *HardwareAddress // nil = not reported
}

// storedSensor is what identity resolution knows about one sensor of the board.
type storedSensor struct {
	ID           int64
	SensorTypeID int64
	Name         string
	ChipModel    string // "" = unknown
	Position     string // "" = no hardware address
	HoldsName    bool
	Retired      bool
	// WantedPosition is where a waiting rewire moves the sensor.
	WantedPosition string
	// RenameTo is the name of the owner's open rename; RenameWaiting is true
	// until the board accepts it.
	RenameTo      string
	RenameID      int64
	RenameWaiting bool
	FormerNames   map[string]bool
}

// compatible reports whether d can be s: the same measurement, and the same
// chip type where both are known.
func (s *storedSensor) compatible(d ReportedSensor) bool {
	return s.SensorTypeID == d.SensorTypeID &&
		(s.ChipModel == "" || d.ChipModel == "" || s.ChipModel == d.ChipModel)
}

// awaitsRenameFrom reports whether name is one s had before a rename still
// waiting on the board, so a report of it must not undo the rename.
func (s *storedSensor) awaitsRenameFrom(name string) bool {
	return s.RenameWaiting && s.HoldsName && !s.Retired && name != s.RenameTo && s.FormerNames[name]
}

func (s *storedSensor) at(position string) bool {
	return position != "" && (s.Position == position || s.WantedPosition == position)
}

// resolveSensors returns the sensor_id each reported sensor is, or 0 for a new
// one. Each pass runs over the whole report before the next, so a weaker match
// never takes a sensor another entry names:
//  1. a rename still waiting on the board, whether it reports the new name or
//     still the old one;
//  2. the name at the position the sensor already has, so a sensor reporting
//     unchanged is never taken for one being renamed to its name;
//  3. the name: a retired or inactive sensor returning under its own name, or
//     one that moved to other wiring;
//  4. the hardware position, for a name the board itself changed.
func resolveSensors(reported []ReportedSensor, stored []storedSensor) []int64 {
	ids := make([]int64, len(reported))
	claimed := map[int64]bool{}
	pass := func(rank func(ReportedSensor, *storedSensor) []int64) {
		for i, d := range reported {
			if ids[i] != 0 {
				continue
			}
			var best []int64
			var bestID int64
			for j := range stored {
				s := &stored[j]
				if claimed[s.ID] || !s.compatible(d) {
					continue
				}
				r := rank(d, s)
				if r != nil && (best == nil || ranksAbove(r, best)) {
					best, bestID = r, s.ID
				}
			}
			if bestID != 0 {
				ids[i] = bestID
				claimed[bestID] = true
			}
		}
	}

	namedAt := func(d ReportedSensor, position string) bool {
		for j := range stored {
			s := &stored[j]
			if s.Name == d.Name && s.compatible(d) && s.at(position) {
				return true
			}
		}
		return false
	}
	pass(func(d ReportedSensor, s *storedSensor) []int64 {
		if !s.RenameWaiting || s.Retired {
			return nil
		}
		pos := PositionKey(d.HW)
		// Another sensor of that name at this position is what the board means.
		renamed := s.RenameTo == d.Name && (s.at(pos) || !namedAt(d, pos))
		notYet := s.FormerNames[d.Name] && s.at(pos)
		if !renamed && !notYet {
			return nil
		}
		// Position first: another waiting rename may take this one's old name.
		return []int64{flag(s.at(pos)), s.RenameID}
	})
	pass(func(d ReportedSensor, s *storedSensor) []int64 {
		pos := PositionKey(d.HW)
		if pos == "" || s.Name != d.Name || s.Position != pos {
			return nil
		}
		return []int64{flag(s.HoldsName), s.ID}
	})
	pass(func(d ReportedSensor, s *storedSensor) []int64 {
		named := s.Name == d.Name
		renamed := s.RenameTo == d.Name && !s.Retired
		if !named && !renamed {
			return nil
		}
		return []int64{flag(named && s.HoldsName), flag(renamed), flag(s.at(PositionKey(d.HW))), s.ID}
	})
	pass(func(d ReportedSensor, s *storedSensor) []int64 {
		if !s.HoldsName || s.Retired || d.HW == nil || s.Position != PositionKey(d.HW) {
			return nil
		}
		return []int64{s.ID}
	})
	return ids
}

func ranksAbove(a, b []int64) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
