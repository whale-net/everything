// Package models exposes LeafLab's printable enclosure catalogue with its
// packaged OpenSCAD scripts and default STLs.
package models

import "fmt"

// Model is one printable part in the enclosure catalogue.
type Model struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Enclosure    string   `json:"enclosure"`
	Quantity     string   `json:"quantity"`
	QuantityNote string   `json:"quantity_note,omitempty"`
	Alternative  bool     `json:"alternative,omitempty"`
	Orientation  string   `json:"orientation"`
	Supports     string   `json:"supports"`
	Material     string   `json:"material"`
	Hardware     []string `json:"hardware,omitempty"`
	Reference    bool     `json:"reference,omitempty"`
	ScriptPath   string   `json:"script_path"`
	ScriptDeps   []string `json:"script_deps,omitempty"`
}

// Enclosure groups the models for one enclosure design.
type Enclosure struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Holds  string  `json:"holds"`
	Models []Model `json:"models"`
}

// Enclosures returns every enclosure and its models in stable order.
func Enclosures() []Enclosure {
	// The catalogue data is populated by the implementation phase.
	return nil
}

// ByID returns the model with the given id.
func ByID(id string) (Model, bool) {
	for _, enc := range Enclosures() {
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
