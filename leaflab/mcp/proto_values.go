package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
)

// MuxHopItem is one I2C multiplexer position.
type MuxHopItem struct {
	MuxAddress uint32 `json:"mux_address" jsonschema:"multiplexer I2C address, as a number (0x70 is 112)"`
	MuxChannel uint32 `json:"mux_channel"`
}

const (
	chipTypePrefix   = "CHIP_TYPE_"
	sensorTypePrefix = "SENSOR_TYPE_"
)

// parseEnum reads a protobuf enum value given with or without its prefix, in
// any case. An empty value is the enum's zero.
func parseEnum(what, prefix, raw string, values map[string]int32) (int32, error) {
	name := strings.ToUpper(strings.TrimSpace(raw))
	if name == "" {
		return 0, nil
	}
	if v, ok := values[prefix+strings.TrimPrefix(name, prefix)]; ok {
		return v, nil
	}
	var known []string
	for _, n := range slices.Sorted(maps.Keys(values)) {
		if values[n] != 0 {
			known = append(known, enumName(prefix, n))
		}
	}
	return 0, fmt.Errorf("unknown %s %q (expected one of %s)", what, raw, strings.Join(known, ", "))
}

func enumName(prefix, full string) string {
	return strings.ToLower(strings.TrimPrefix(full, prefix))
}

func parseChipType(raw string) (configpb.ChipType, error) {
	v, err := parseEnum("chip_type", chipTypePrefix, raw, configpb.ChipType_value)
	return configpb.ChipType(v), err
}

func parseSensorType(raw string) (firmwarepb.SensorType, error) {
	v, err := parseEnum("sensor_type", sensorTypePrefix, raw, firmwarepb.SensorType_value)
	return firmwarepb.SensorType(v), err
}

func chipTypeName(t configpb.ChipType) string { return enumName(chipTypePrefix, t.String()) }

func sensorTypeName(t firmwarepb.SensorType) string { return enumName(sensorTypePrefix, t.String()) }

func muxHop(in *MuxHopItem) *configpb.MuxHop {
	if in == nil {
		return nil
	}
	return &configpb.MuxHop{MuxAddress: in.MuxAddress, MuxChannel: in.MuxChannel}
}

func muxItem(hop *configpb.MuxHop) *MuxHopItem {
	if hop == nil {
		return nil
	}
	return &MuxHopItem{MuxAddress: hop.GetMuxAddress(), MuxChannel: hop.GetMuxChannel()}
}

func muxItems(path []*configpb.MuxHop) []MuxHopItem {
	out := make([]MuxHopItem, 0, len(path))
	for _, hop := range path {
		if item := muxItem(hop); item != nil {
			out = append(out, *item)
		}
	}
	return out
}

func hexAddress(address uint32) string { return fmt.Sprintf("0x%02X", address) }
