package components

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestTimeSeriesDataWireKeys pins the JSON keys the chart's client script reads.
func TestTimeSeriesDataWireKeys(t *testing.T) {
	data := TimeSeriesData{
		From:     100,
		To:       200,
		TimeZone: "UTC",
		Series: []TimeSeries{{
			Label: "s",
			Unit:  "C",
			Points: []TimeSeriesPoint{{T: 150, V: 1.5, Min: 1, Max: 2, Count: 3, GapBefore: true}},
		}},
		Notices: []string{},
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out := string(raw)
	for _, key := range []string{`"from":100`, `"to":200`, `"time_zone":"UTC"`, `"bucketed":false`,
		`"label":"s"`, `"unit":"C"`, `"gap_before":true`, `"count":3`, `"min":1`, `"max":2`, `"notices":[]`} {
		if !strings.Contains(out, key) {
			t.Errorf("marshalled data missing %s: %s", key, out)
		}
	}
}
