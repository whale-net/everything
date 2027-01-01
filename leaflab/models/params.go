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
