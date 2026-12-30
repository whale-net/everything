package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCanonicalUnit(t *testing.T) {
	cases := []struct {
		name       string
		sensorType string
		input      string
		wantCanon  string
		wantKnown  bool
	}{
		// Temperature (Celsius)
		{name: "degC", sensorType: "temperature", input: "degC", wantCanon: "degC", wantKnown: true},
		{name: "degree C symbol", sensorType: "temperature", input: "°C", wantCanon: "degC", wantKnown: true},
		{name: "bare C", sensorType: "temperature", input: "C", wantCanon: "degC", wantKnown: true},
		{name: "celsius lowercase", sensorType: "temperature", input: "celsius", wantCanon: "degC", wantKnown: true},
		{name: "Celsius mixed case", sensorType: "temperature", input: "Celsius", wantCanon: "degC", wantKnown: true},
		{name: "degC with spaces", sensorType: "temperature", input: "  degc  ", wantCanon: "degC", wantKnown: true},

		// Relative humidity / percentage
		{name: "pct", sensorType: "humidity", input: "pct", wantCanon: "pct", wantKnown: true},
		{name: "percent sign", sensorType: "humidity", input: "%", wantCanon: "pct", wantKnown: true},
		{name: "%RH", sensorType: "humidity", input: "%RH", wantCanon: "pct", wantKnown: true},
		{name: "%rh lowercase", sensorType: "humidity", input: "%rh", wantCanon: "pct", wantKnown: true},
		{name: "percent word", sensorType: "humidity", input: "percent", wantCanon: "pct", wantKnown: true},

		// Illuminance
		{name: "lx", sensorType: "light", input: "lx", wantCanon: "lx", wantKnown: true},
		{name: "lux", sensorType: "light", input: "lux", wantCanon: "lx", wantKnown: true},
		{name: "LUX uppercase", sensorType: "light", input: "LUX", wantCanon: "lx", wantKnown: true},

		// Concentration
		{name: "ppm", sensorType: "eco2", input: "ppm", wantCanon: "ppm", wantKnown: true},
		{name: "PPM uppercase", sensorType: "eco2", input: "PPM", wantCanon: "ppm", wantKnown: true},
		{name: "ppb", sensorType: "tvoc", input: "ppb", wantCanon: "ppb", wantKnown: true},
		{name: "PPB uppercase", sensorType: "tvoc", input: "PPB", wantCanon: "ppb", wantKnown: true},

		// Pressure
		{name: "hPa", sensorType: "pressure", input: "hPa", wantCanon: "hPa", wantKnown: true},
		{name: "mbar", sensorType: "pressure", input: "mbar", wantCanon: "hPa", wantKnown: true},
		{name: "hpa lowercase", sensorType: "pressure", input: "hpa", wantCanon: "hPa", wantKnown: true},

		// Unrecognised or empty
		{name: "empty", sensorType: "temperature", input: "", wantCanon: "", wantKnown: false},
		{name: "whitespace only", sensorType: "temperature", input: "   ", wantCanon: "", wantKnown: false},
		{name: "fahrenheit unknown", sensorType: "temperature", input: "degF", wantCanon: "", wantKnown: false},
		{name: "kelvin unknown", sensorType: "temperature", input: "K", wantCanon: "", wantKnown: false},
		{name: "arbitrary unit", sensorType: "custom", input: "furlongs", wantCanon: "", wantKnown: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := canonicalUnit(tc.sensorType, tc.input)
			assert.Equal(t, tc.wantKnown, ok)
			assert.Equal(t, tc.wantCanon, got)

			if tc.wantKnown {
				assert.Equal(t, tc.wantCanon, seriesUnit(tc.sensorType, tc.input))
			} else {
				assert.Equal(t, tc.input, seriesUnit(tc.sensorType, tc.input))
			}
		})
	}
}
