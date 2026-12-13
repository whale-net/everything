// Package envlayers resolves a session's effective container environment from
// its ordered layers and reports which layer each variable came from, so the
// started session and the Deployment page's badges cannot disagree.
package envlayers

import (
	"fmt"
	"strings"
)

// Source identifies which layer supplied a resolved variable's value.
type Source string

const (
	// GameDefault is the env strategy's game-scoped base template.
	GameDefault Source = "game_default"
	// Config is the config's env template or a config-level env patch.
	Config Source = "config"
	// DeploymentOverride is a deployment-level env patch.
	DeploymentOverride Source = "deployment_override"
)

// Layer is one precedence level. Template is applied first, then each
// properties-format (KEY=VALUE lines) entry in Contents in order; later wins.
type Layer struct {
	Source   Source
	Template map[string]string
	Contents []string
}

// Entry is a resolved variable's value and the layer that supplied it.
type Entry struct {
	Value  string
	Source Source
}

// Resolve merges layers in order (later wins) into key -> Entry. Blank lines
// and # comments in Contents are skipped; a line without "=" or with an empty
// key is an error.
func Resolve(layers []Layer) (map[string]Entry, error) {
	out := make(map[string]Entry)
	for _, l := range layers {
		for k, v := range l.Template {
			out[k] = Entry{Value: v, Source: l.Source}
		}
		for _, content := range l.Contents {
			kv, err := ParseProperties(content)
			if err != nil {
				return nil, err
			}
			for _, p := range kv {
				out[p[0]] = Entry{Value: p[1], Source: l.Source}
			}
		}
	}
	return out, nil
}

// ParseProperties parses KEY=VALUE lines into ordered key/value pairs.
func ParseProperties(content string) ([][2]string, error) {
	var pairs [][2]string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid env override line %q: expected KEY=VALUE", line)
		}
		pairs = append(pairs, [2]string{key, strings.TrimSpace(value)})
	}
	return pairs, nil
}

// Values flattens resolved entries into key -> value.
func Values(entries map[string]Entry) map[string]string {
	out := make(map[string]string, len(entries))
	for k, e := range entries {
		out[k] = e.Value
	}
	return out
}
