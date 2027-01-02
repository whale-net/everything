// Package models exposes LeafLab's printable enclosure catalogue with its
// packaged OpenSCAD scripts and default STLs.
package models

import "fmt"

// Model is one printable part in the enclosure catalogue.
type Model struct {
	ID               string      `json:"id"`
	Name             string      `json:"name"`
	Description      string      `json:"description"`
	Enclosure        string      `json:"enclosure"`
	Family           string      `json:"family"`
	Quantity         string      `json:"quantity"`
	QuantityNote     string      `json:"quantity_note,omitempty"`
	Alternative      bool        `json:"alternative,omitempty"`
	Orientation      string      `json:"orientation"`
	Supports         string      `json:"supports"`
	Material         string      `json:"material"`
	Hardware         []string    `json:"hardware,omitempty"`
	Reference        bool        `json:"reference,omitempty"`
	ScriptPath       string      `json:"script_path"`
	ScriptDeps       []string    `json:"script_deps,omitempty"`
	Parameters       []Parameter `json:"parameters,omitempty"`
	NoParametersNote string      `json:"no_parameters_note,omitempty"`
	FixedNote        string      `json:"fixed_note,omitempty"`
}

// Enclosure groups the models for one enclosure design.
type Enclosure struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Holds  string  `json:"holds"`
	Models []Model `json:"models"`
}

// Family is a named group of like models inside one enclosure.
type Family struct {
	Name   string
	Models []Model
}

// Families returns the enclosure's models grouped by Family in first-appearance
// order.
func (e Enclosure) Families() []Family {
	var out []Family
	index := map[string]int{}
	for _, m := range e.Models {
		i, ok := index[m.Family]
		if !ok {
			i = len(out)
			index[m.Family] = i
			out = append(out, Family{Name: m.Family})
		}
		out[i].Models = append(out[i].Models, m)
	}
	return out
}

const (
	boxLibDep     = "breakout_box/box_lib.scad"
	carrierLibDep = "breakout_carrier/carrier_lib.scad"
	hubLibDep     = "sensor_hub/hub_lib.scad"
	muxDimsDep    = "breakout_box/mux_dims.scad"
	sensorDimsDep = "breakout_box/sensor_dims.scad"
	perfboardDep  = "breakout_carrier/perfboard.scad"
	mountDep      = "smart_pot/mount.scad"
	portsDep      = "smart_pot/ports.scad"
	sboxDep       = "smart_pot/sbox.scad"

	materialPLAOrPETG = "PLA or PETG"
	supportsNone      = "None"
)

var catalog = []Enclosure{
	{
		ID:    "breakout_box",
		Name:  "Breakout boxes",
		Holds: "TCA9548A multiplexer and individual SHT31-D or BH1750 sensor breakouts",
		Models: []Model{
			{
				ID:          "mux_box",
				Name:        "Mux box body",
				Description: "Mux enclosure body, 36 × 26 × 16 mm inside, with four bosses for the TCA9548A M3 holes, a Ø6 main-bus exit and four Ø4.2 channel exits.",
				Enclosure:   "breakout_box",
				Family:      "Mux",
				Quantity:    "1 per mux build",
				Orientation: "Bottom down",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware: []string{
					"TCA9548A I2C mux (HW-617)",
					"4 × M3 self-tapping screws",
					"Duct tape or a 3M Command strip for the mounting ears",
				},
				ScriptPath: "breakout_box/mux_box.scad",
				ScriptDeps: []string{boxLibDep, muxDimsDep},
				Parameters: []Parameter{
					withMates(paramMuxBoardL, "mux_lid"),
					withMates(paramMuxBoardW, "mux_lid"),
					withMates(paramMuxHoleInset),
				},
			},
			{
				ID:          "mux_lid",
				Name:        "Mux lid",
				Description: "Plain friction-fit lid for the mux box.",
				Enclosure:   "breakout_box",
				Family:      "Mux",
				Quantity:    "1 per mux box",
				Orientation: "Plug up",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware:    []string{"None"},
				ScriptPath:  "breakout_box/mux_lid.scad",
				ScriptDeps:  []string{boxLibDep, muxDimsDep},
				Parameters: []Parameter{
					withMates(paramMuxBoardL, "mux_box"),
					withMates(paramMuxBoardW, "mux_box"),
				},
			},
			{
				ID:          "sensor_box",
				Name:        "Sensor box body",
				Description: "Sensor enclosure body, 22 × 16 × 14 mm inside, with one Ø4.5 cable exit; fits an SHT31-D or BH1750.",
				Enclosure:   "breakout_box",
				Family:      "Sensor",
				Quantity:    "1 per sensor",
				Orientation: "Bottom down",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware: []string{
					"SHT31-D or BH1750 sensor breakout",
					"Duct tape or a 3M Command strip for the mounting ears",
				},
				ScriptPath: "breakout_box/sensor_box.scad",
				ScriptDeps: []string{boxLibDep, sensorDimsDep},
				Parameters: []Parameter{
					withMates(paramSensorIX, "sensor_lid"),
					withMates(paramSensorIY, "sensor_lid"),
					withMates(paramSensorIH),
				},
			},
			{
				ID:          "sensor_lid",
				Name:        "Sensor lid",
				Description: "Sensor friction-fit lid with four vent slots for air and light.",
				Enclosure:   "breakout_box",
				Family:      "Sensor",
				Quantity:    "1 per sensor",
				Orientation: "Plug up",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware:    []string{"None"},
				ScriptPath:  "breakout_box/sensor_lid.scad",
				ScriptDeps:  []string{boxLibDep, sensorDimsDep},
				Parameters: []Parameter{
					withMates(paramSensorIX, "sensor_box"),
					withMates(paramSensorIY, "sensor_box"),
				},
			},
		},
	},
	{
		ID:    "breakout_carrier",
		Name:  "Perfboard breakout carrier",
		Holds: "Four I2C sensor ports on a 2 × 8 cm strip perfboard fed by an ESP32 lead",
		Models: []Model{
			{
				ID:           "perfboard",
				Name:         "Strip perfboard reference model",
				Description:  "Parametric generator for the 2 × 8 cm strip perfboard: six drilled rows, 26 drilled columns plus one pad column at each short end, 2.54 mm pitch.",
				Enclosure:    "breakout_carrier",
				Family:       "Board reference",
				Quantity:     "Not printed (reference)",
				QuantityNote: "Fit and reference model of a bought 2 × 8 cm strip perfboard, not a part to print.",
				Orientation:  "Flat, pad face up",
				Supports:     supportsNone,
				Material:     materialPLAOrPETG,
				Hardware:     []string{"None"},
				Reference:    true,
				ScriptPath:   "breakout_carrier/perfboard.scad",
				Parameters: []Parameter{
					withMates(paramBoardL, "carrier_body", "carrier_lid"),
					withMates(paramBoardW, "carrier_body", "carrier_lid"),
				},
			},
			{
				ID:          "carrier_body",
				Name:        "Carrier body",
				Description: "Carrier enclosure body, 92 × 40 × 22 mm inside, with four board posts, corner guides, four 18 × 8 mm cable ports and a Ø6 ESP32 lead entry.",
				Enclosure:   "breakout_carrier",
				Family:      "Carrier",
				Quantity:    "1",
				Orientation: "Bottom down",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware: []string{
					"2 × 8 cm strip perfboard",
					"4 × KF301 4-way 5.08 mm screw blocks",
					"ESP32 lead",
				},
				ScriptPath: "breakout_carrier/carrier_body.scad",
				ScriptDeps: []string{carrierLibDep, boxLibDep, perfboardDep},
				Parameters: []Parameter{
					withMates(paramBoardL, "perfboard", "carrier_lid"),
					withMates(paramBoardW, "perfboard", "carrier_lid"),
				},
			},
			{
				ID:          "carrier_lid",
				Name:        "Carrier lid",
				Description: "Plain friction-fit lid for the carrier body; print plug up.",
				Enclosure:   "breakout_carrier",
				Family:      "Carrier",
				Quantity:    "1",
				Orientation: "Plug up",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware:    []string{"None"},
				ScriptPath:  "breakout_carrier/carrier_lid.scad",
				ScriptDeps:  []string{carrierLibDep, boxLibDep, perfboardDep},
				Parameters: []Parameter{
					withMates(paramBoardL, "perfboard", "carrier_body"),
					withMates(paramBoardW, "perfboard", "carrier_body"),
				},
			},
			{
				ID:               "port_blank",
				Name:             "Cable-port blanking lid",
				Description:      "Friction-fit blanking lid for an unused 18 × 8 mm cable port.",
				Enclosure:        "breakout_carrier",
				Family:           "Accessories",
				Quantity:         "1 per unused port (0–4)",
				QuantityNote:     "Print one blank for each unused cable port.",
				Orientation:      "Plug up",
				Supports:         supportsNone,
				Material:         materialPLAOrPETG,
				Hardware:         []string{"None"},
				ScriptPath:       "breakout_carrier/port_blank.scad",
				ScriptDeps:       []string{carrierLibDep, boxLibDep, perfboardDep},
				NoParametersNote: noParamsPortBlank,
			},
		},
	},
	{
		ID:    "sensor_hub",
		Name:  "Sensor hub",
		Holds: "TCA9548A multiplexer plus SHT31-D and BH1750 sensors in one fused enclosure",
		Models: []Model{
			{
				ID:           "hub_body",
				Name:         "Sensor hub body (Ø6 bus hole)",
				Description:  "Fused body with a mux bay (36 × 26 × 16 mm), two sensor pods and two open-topped wire slots; Ø6 main-bus exit in the -X wall.",
				Enclosure:    "sensor_hub",
				Family:       "Hub bodies",
				Quantity:     "1",
				QuantityNote: "Alternative to hub_body_terminal — print one of the two.",
				Alternative:  true,
				Orientation:  "Bottom down",
				Supports:     supportsNone,
				Material:     materialPLAOrPETG,
				Hardware: []string{
					"TCA9548A I2C mux (HW-617)",
					"4 × M3 self-tapping screws",
					"SHT31-D sensor breakout",
					"BH1750 sensor breakout",
					"Duct tape or a 3M Command strip for the mounting ears",
				},
				ScriptPath: "sensor_hub/hub_body.scad",
				ScriptDeps: []string{hubLibDep, boxLibDep, muxDimsDep},
				Parameters: []Parameter{
					withMates(paramMuxBoardL, "hub_lid_mux"),
					withMates(paramMuxBoardW, "hub_lid_mux"),
					withMates(paramMuxHoleInset),
				},
				FixedNote: fixedHubPods,
			},
			{
				ID:           "hub_body_terminal",
				Name:         "Sensor hub body (terminal block)",
				Description:  "Fused body variant that swaps the Ø6 bus hole for an open-top tower seating a 4-way 5.08 mm KF301-style screw block, with a pin chase into the mux bay.",
				Enclosure:    "sensor_hub",
				Family:       "Hub bodies",
				Quantity:     "1",
				QuantityNote: "Alternative to hub_body — print one of the two.",
				Alternative:  true,
				Orientation:  "Bottom down",
				Supports:     supportsNone,
				Material:     materialPLAOrPETG,
				Hardware: []string{
					"TCA9548A I2C mux (HW-617)",
					"4 × M3 self-tapping screws",
					"4-way 5.08 mm KF301-style screw block",
					"SHT31-D sensor breakout",
					"BH1750 sensor breakout",
					"Duct tape or a 3M Command strip for the mounting ears",
				},
				ScriptPath: "sensor_hub/hub_body_terminal.scad",
				ScriptDeps: []string{hubLibDep, boxLibDep, muxDimsDep},
				Parameters: []Parameter{
					withMates(paramMuxBoardL, "hub_lid_mux"),
					withMates(paramMuxBoardW, "hub_lid_mux"),
					withMates(paramMuxHoleInset),
				},
				FixedNote: fixedHubPods,
			},
			{
				ID:          "hub_lid_mux",
				Name:        "Sensor hub mux lid",
				Description: "Plain friction-fit lid for the sensor hub mux bay.",
				Enclosure:   "sensor_hub",
				Family:      "Lids",
				Quantity:    "1",
				Orientation: "Plug up",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware:    []string{"None"},
				ScriptPath:  "sensor_hub/hub_lid_mux.scad",
				ScriptDeps:  []string{hubLibDep, boxLibDep, muxDimsDep},
				Parameters: []Parameter{
					withMates(paramMuxBoardL, "hub_body", "hub_body_terminal"),
					withMates(paramMuxBoardW, "hub_body", "hub_body_terminal"),
				},
			},
			{
				ID:               "hub_lid_humid",
				Name:             "Sensor hub humidity pod lid",
				Description:      "Friction-fit lid for the SHT31-D pod with three louver slots starting over the DFN aperture.",
				Enclosure:        "sensor_hub",
				Family:           "Lids",
				Quantity:         "1",
				Orientation:      "Plug up",
				Supports:         supportsNone,
				Material:         materialPLAOrPETG,
				Hardware:         []string{"None"},
				ScriptPath:       "sensor_hub/hub_lid_humid.scad",
				ScriptDeps:       []string{hubLibDep, boxLibDep, muxDimsDep},
				NoParametersNote: noParamsHubLidHumid,
			},
		},
	},
	{
		ID:    "smart_pot",
		Name:  "Smart pot",
		Holds: "90/120 mm nursery pot liner, TCA9548A mux, add-on sensor box for SHT31-D and BH1750, and optional soil probe",
		Models: []Model{
			{
				ID:          "smart_pot",
				Name:        "Smart-pot outer shell",
				Description: "Fluted pot shell that prints base first with no supports: chamfered side mux bay with side cable slots, a dished drain base and optional dovetail expansion rails at the rim.",
				Enclosure:   "smart_pot",
				Family:      "Shell",
				Quantity:    "1",
				Orientation: "Upright",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware: []string{
					"TCA9548A I2C mux (HW-617)",
					"4 × M3 self-tapping screws",
					"90/120 mm tapered nursery pot liner",
				},
				ScriptPath: "smart_pot/smart_pot.scad",
				ScriptDeps: []string{mountDep},
				Parameters: []Parameter{
					withMates(paramLinerBaseD, "pot_sensor_box"),
					withMates(paramLinerTopD, "pot_sensor_box"),
					withMates(paramLinerH, "pot_sensor_box"),
					paramMountCount,
				},
			},
			{
				ID:          "pot_sensor_box",
				Name:        "Add-on sensor box + mux holder",
				Description: "Slides onto a rim expansion rail: SHT31-D and BH1750 drop into top slots above holder ledges, and the TCA9548A mux holder is merged under the box with side cable ports.",
				Enclosure:   "smart_pot",
				Family:      "Sensor box",
				Quantity:    "1",
				Orientation: "Upright",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware: []string{
					"SHT31-D sensor breakout",
					"BH1750 sensor breakout",
					"Optional capacitive soil-moisture probe",
				},
				ScriptPath: "smart_pot/pot_sensor_box.scad",
				ScriptDeps: []string{mountDep, portsDep, sboxDep},
				Parameters: []Parameter{
					withMates(paramLinerBaseD, "smart_pot"),
					withMates(paramLinerTopD, "smart_pot"),
					withMates(paramLinerH, "smart_pot"),
				},
				FixedNote: fixedSmartPotBay,
			},
			{
				ID:          "pot_sensor_lid",
				Name:        "Sensor-box lid",
				Description: "Vented friction-fit lid for the add-on sensor box; covers the SHT31-D and BH1750 cavity.",
				Enclosure:   "smart_pot",
				Family:      "Sensor box",
				Quantity:    "1",
				Orientation: "Upright",
				Supports:    supportsNone,
				Material:    materialPLAOrPETG,
				Hardware:    []string{"None"},
				ScriptPath:  "smart_pot/pot_sensor_lid.scad",
				ScriptDeps:  []string{sboxDep},
				NoParametersNote: noParamsSensorLid,
			},
			{
				ID:               "cable_blank",
				Name:             "Cable-slot blank",
				Description:      "Friction-fit blank that closes an unused mux-bay cable slot.",
				Enclosure:        "smart_pot",
				Family:           "Port blanks",
				Quantity:         "1 per unused slot",
				QuantityNote:     "Optional; print one for each cable slot you leave unused.",
				Orientation:      "Upright",
				Supports:         supportsNone,
				Material:         materialPLAOrPETG,
				Hardware:         []string{"None"},
				ScriptPath:       "smart_pot/cable_blank.scad",
				ScriptDeps:       []string{portsDep},
				NoParametersNote: noParamsCableBlank,
			},
			{
				ID:               "power_blank",
				Name:             "Power-slot blank",
				Description:      "Friction-fit blank that closes the mux-bay power-in slot.",
				Enclosure:        "smart_pot",
				Family:           "Port blanks",
				Quantity:         "1",
				QuantityNote:     "Optional; print if the power-in slot is left unused.",
				Orientation:      "Upright",
				Supports:         supportsNone,
				Material:         materialPLAOrPETG,
				Hardware:         []string{"None"},
				ScriptPath:       "smart_pot/power_blank.scad",
				ScriptDeps:       []string{portsDep},
				NoParametersNote: noParamsPowerBlank,
			},
			{
				ID:               "feet",
				Name:             "Glue-in feet",
				Description:      "Optional glue-in pegs for the four sockets in the dished base; the file contains all four feet.",
				Enclosure:        "smart_pot",
				Family:           "Feet",
				Quantity:         "1 print (4 pegs)",
				QuantityNote:     "Optional; print the file once, it already contains all four feet.",
				Orientation:      "Upright",
				Supports:         supportsNone,
				Material:         materialPLAOrPETG,
				Hardware:         []string{"None"},
				ScriptPath:       "smart_pot/feet.scad",
				NoParametersNote: noParamsFeet,
			},
		},
	},
}

// Enclosures returns every enclosure and its models in stable order.
func Enclosures() []Enclosure {
	out := make([]Enclosure, len(catalog))
	copy(out, catalog)
	return out
}

// ByID returns the model with the given id.
func ByID(id string) (Model, bool) {
	for _, enc := range catalog {
		for _, m := range enc.Models {
			if m.ID == id {
				return m, true
			}
		}
	}
	return Model{}, false
}

// STLFileName returns the packaged default STL file name for id.
func STLFileName(id string) string {
	return fmt.Sprintf("leaflab-%s.stl", id)
}
