package models

// Parameter is one customizable dimension declared by a model script.
type Parameter struct {
	Name    string   `json:"name"`
	Label   string   `json:"label"`
	Measure string   `json:"measure"`
	Unit    string   `json:"unit"`
	Default float64  `json:"default"`
	Min     float64  `json:"min"`
	Max     float64  `json:"max"`
	Step    float64  `json:"step"`
	Mates   []string `json:"mates"`
}

// Parameter defaults and ranges mirror the OpenSCAD customizer annotations
// (`// [min:step:max]`) in leaflab/enclosures.
var (
	paramLinerBaseD = Parameter{
		Name:    "liner_base_d",
		Label:   "Liner diameter at the outside base",
		Measure: "Put calipers across the outside bottom of the nursery pot liner.",
		Unit:    "mm",
		Default: 90,
		Min:     75,
		Max:     95,
		Step:    5,
	}
	paramLinerTopD = Parameter{
		Name:    "liner_top_d",
		Label:   "Liner diameter at the outside rim",
		Measure: "Put calipers across the outside rim of the nursery pot liner.",
		Unit:    "mm",
		Default: 120,
		Min:     105,
		Max:     145,
		Step:    5,
	}
	paramLinerH = Parameter{
		Name:    "liner_h",
		Label:   "Liner height from outside bottom to rim",
		Measure: "Put calipers from the outside bottom to the top rim of the nursery pot liner.",
		Unit:    "mm",
		Default: 100,
		Min:     80,
		Max:     130,
		Step:    5,
	}
	paramMountCount = Parameter{
		Name:    "mount_count",
		Label:   "Rim mount rails",
		Measure: "Set to 0 for no rim rails, 1 for one on the mux side, or 2 for one on each side.",
		Unit:    "count",
		Default: 2,
		Min:     0,
		Max:     2,
		Step:    1,
	}
	paramMuxBoardL = Parameter{
		Name:    "mux_board_l",
		Label:   "Mux board length along its long edge",
		Measure: "Put calipers along the long edge of the TCA9548A board.",
		Unit:    "mm",
		Default: 31.5,
		Min:     24,
		Max:     40,
		Step:    0.1,
	}
	paramMuxBoardW = Parameter{
		Name:    "mux_board_w",
		Label:   "Mux board width across its short edge",
		Measure: "Put calipers across the short edge of the TCA9548A board.",
		Unit:    "mm",
		Default: 21.4,
		Min:     20.5,
		Max:     30,
		Step:    0.1,
	}
	paramMuxHoleInset = Parameter{
		Name:    "mux_hole_inset",
		Label:   "Mux board hole inset from a corner",
		Measure: "Put calipers from a corner of the TCA9548A board to the centre of its mounting hole.",
		Unit:    "mm",
		Default: 4.5,
		Min:     3,
		Max:     6,
		Step:    0.5,
	}
	paramSensorIX = Parameter{
		Name:    "sensor_ix",
		Label:   "Sensor cavity length along the long inside wall",
		Measure: "Put calipers wall to wall along the long inside edge of the sensor box cavity.",
		Unit:    "mm",
		Default: 22,
		Min:     18,
		Max:     30,
		Step:    1,
	}
	paramSensorIY = Parameter{
		Name:    "sensor_iy",
		Label:   "Sensor cavity width across the short inside wall",
		Measure: "Put calipers wall to wall along the short inside edge of the sensor box cavity.",
		Unit:    "mm",
		Default: 16,
		Min:     12,
		Max:     24,
		Step:    1,
	}
	paramSensorIH = Parameter{
		Name:    "sensor_ih",
		Label:   "Sensor cavity height from inside floor to rim",
		Measure: "Put calipers from the inside floor to the rim of the sensor box cavity.",
		Unit:    "mm",
		Default: 14,
		Min:     12,
		Max:     24,
		Step:    1,
	}
	paramBoardL = Parameter{
		Name:    "board_l",
		Label:   "Perfboard length along its long edge",
		Measure: "Put calipers along the long edge of the 2 × 8 cm strip perfboard.",
		Unit:    "mm",
		Default: 80,
		Min:     73.5,
		Max:     100,
		Step:    0.5,
	}
	paramBoardW = Parameter{
		Name:    "board_w",
		Label:   "Perfboard width across its hole rows",
		Measure: "Put calipers across the short edge of the strip perfboard, across the six hole rows.",
		Unit:    "mm",
		Default: 20,
		Min:     16,
		Max:     30,
		Step:    0.5,
	}
)

const (
	noParamsFeet        = "Has no adjustable sizes: the glue-in pegs are sized for the fixed 8 mm sockets in the pot base."
	noParamsPortBlank   = "Has no adjustable sizes: it is a fixed friction-fit blank for one 18 × 8 mm cable port."
	noParamsHubLidHumid = "Has no adjustable sizes: it is a fixed friction-fit lid for the fixed SHT31-D pod."
	noParamsSensorLid   = "Has no adjustable sizes: it is a fixed friction-fit lid for the fused bottom sensor box."
	noParamsCableBlank  = "Has no adjustable sizes: it is a fixed friction-fit blank for one mux-bay cable slot."
	noParamsPowerBlank  = "Has no adjustable sizes: it is a fixed friction-fit blank for the mux-bay power-in slot."
	fixedSmartPotBay    = "The side mux bay (34 × 38 × 20 mm inside for the TCA9548A) and the fused bottom sensor box are fixed, so they do not change with the liner size."
	fixedHubPods        = "The SHT31-D and BH1750 pods are fixed size, so they do not change with the mux board size."
)

// withMates returns a copy of p naming the other models that take the same value.
func withMates(p Parameter, mates ...string) Parameter {
	p.Mates = append([]string{}, mates...)
	return p
}
