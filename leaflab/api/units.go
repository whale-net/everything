package main

import "strings"

// canonicalUnit maps known unit spellings to one canonical string without
// converting numeric values. Unknown or empty spellings return known=false.
func canonicalUnit(sensorType, unit string) (canon string, known bool) {
	_ = sensorType
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "degc", "°c", "c", "celsius":
		return "degC", true
	case "pct", "%", "%rh", "percent":
		return "pct", true
	case "lx", "lux":
		return "lx", true
	case "ppm":
		return "ppm", true
	case "ppb":
		return "ppb", true
	case "hpa", "mbar":
		return "hPa", true
	default:
		return "", false
	}
}

// seriesUnit returns the canonical unit spelling when recognised, or the raw
// unit string otherwise.
func seriesUnit(sensorType, rawUnit string) string {
	if canon, ok := canonicalUnit(sensorType, rawUnit); ok {
		return canon
	}
	return rawUnit
}
