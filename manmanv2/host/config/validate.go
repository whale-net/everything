package config

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	manman "github.com/whale-net/everything/manmanv2/models"
	"gopkg.in/yaml.v3"
)

// ValidatePatch reports whether a patch for a strategy of strategyType parses
// in patchFormat (empty = the strategy type's default). Non-structured
// strategies always pass. warnings name top-level patch keys absent from a
// non-empty baseTemplate; they never block a save.
func ValidatePatch(strategyType, patchFormat, content, baseTemplate string) (warnings []string, err error) {
	var patch, base interface{}
	switch strategyType {
	case manman.StrategyTypeFileJSON:
		if patchFormat == manman.PatchFormatJSONPatch {
			var ops []jsonPatchOp
			if err := json.Unmarshal([]byte(content), &ops); err != nil {
				return nil, fmt.Errorf("invalid json_patch operations: %w", err)
			}
			return nil, nil
		}
		if err := json.Unmarshal([]byte(content), &patch); err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
		if strings.TrimSpace(baseTemplate) != "" && json.Unmarshal([]byte(baseTemplate), &base) != nil {
			base = nil
		}
	case manman.StrategyTypeFileYAML:
		if err := yaml.Unmarshal([]byte(content), &patch); err != nil {
			return nil, fmt.Errorf("invalid YAML: %w", err)
		}
		if strings.TrimSpace(baseTemplate) != "" && yaml.Unmarshal([]byte(baseTemplate), &base) != nil {
			base = nil
		}
	default:
		return nil, nil
	}
	return unknownTopLevelKeys(base, patch), nil
}

// unknownTopLevelKeys returns patch's top-level keys absent from base, sorted.
// Nothing is reported unless both are objects.
func unknownTopLevelKeys(base, patch interface{}) []string {
	baseObj, ok := base.(map[string]interface{})
	if !ok {
		return nil
	}
	patchObj, ok := patch.(map[string]interface{})
	if !ok {
		return nil
	}
	var keys []string
	for k := range patchObj {
		if _, ok := baseObj[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	warnings := make([]string, 0, len(keys))
	for _, k := range keys {
		warnings = append(warnings, fmt.Sprintf("key %q is not in the base template", k))
	}
	if len(warnings) == 0 {
		return nil
	}
	return warnings
}
