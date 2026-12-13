// Package envlayers resolves a session's effective container environment from
// its ordered layers and reports which layer each variable came from, so the
// started session and the Deployment page's badges cannot disagree.
package envlayers

import "errors"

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

// ErrNotImplemented is returned by the scaffold until Resolve is implemented.
var ErrNotImplemented = errors.New("envlayers: not implemented")

// Resolve merges layers in order (later wins) into key -> Entry.
func Resolve(layers []Layer) (map[string]Entry, error) {
	return nil, ErrNotImplemented
}

// Values flattens resolved entries into key -> value.
func Values(entries map[string]Entry) map[string]string {
	out := make(map[string]string, len(entries))
	for k, e := range entries {
		out[k] = e.Value
	}
	return out
}
