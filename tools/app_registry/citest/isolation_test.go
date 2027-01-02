package citest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// workflowIsolation is the subset of a workflow file's top-level shape this
// test cares about: which concurrency group it claims, and which events it
// triggers on. `on:` can be a bare string, a list of strings, or a map of
// event name -> config, so it's decoded as a yaml.Node and walked by hand
// rather than into a fixed Go type.
type workflowIsolation struct {
	Concurrency struct {
		Group string `yaml:"group"`
	} `yaml:"concurrency"`
	Triggers []string
}

// decodeWorkflowIsolation reads path (repo-relative to dir) and extracts its
// concurrency group and trigger event names.
func decodeWorkflowIsolation(t *testing.T, dir, path string) workflowIsolation {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if len(root.Content) == 0 {
		t.Fatalf("%s: empty document", path)
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		t.Fatalf("%s: top-level node is not a mapping", path)
	}

	var out workflowIsolation
	for i := 0; i+1 < len(doc.Content); i += 2 {
		key := doc.Content[i]
		val := doc.Content[i+1]
		switch key.Value {
		case "concurrency":
			var c struct {
				Group string `yaml:"group"`
			}
			if err := val.Decode(&c); err != nil {
				t.Fatalf("%s: decode concurrency: %v", path, err)
			}
			out.Concurrency.Group = c.Group
		case "on":
			out.Triggers = triggerNames(t, path, val)
		}
	}
	return out
}

// triggerNames returns the event names a workflow's `on:` node declares,
// regardless of whether it's a scalar, a sequence, or a mapping.
func triggerNames(t *testing.T, path string, on *yaml.Node) []string {
	t.Helper()
	switch on.Kind {
	case yaml.ScalarNode:
		return []string{on.Value}
	case yaml.SequenceNode:
		var out []string
		for _, n := range on.Content {
			out = append(out, n.Value)
		}
		return out
	case yaml.MappingNode:
		var out []string
		for i := 0; i+1 < len(on.Content); i += 2 {
			out = append(out, on.Content[i].Value)
		}
		return out
	default:
		t.Fatalf("%s: unrecognized `on:` node kind %v", path, on.Kind)
		return nil
	}
}

// requiresBotIdentity does a light textual check that path's job(s) reject
// non-bot triggering_actor values, i.e. that a dispatch-scoped trigger is
// gated to machine callers rather than being a human entry point. This is
// deliberately not a full workflow interpreter -- it just guards against
// the gate being deleted outright.
func requiresBotIdentity(t *testing.T, dir, path string) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Contains(string(data), "github.triggering_actor") &&
		strings.Contains(string(data), `[bot]`)
}

// TestLegacyReleaseWorkflowsRemoved guards the retirement of v1: releases go
// through App Registry's Temporal pipeline (release-v2.yml), and artifact
// retention goes through the worker's archive workflows, so neither legacy
// workflow should ever reappear.
func TestLegacyReleaseWorkflowsRemoved(t *testing.T) {
	dir := filepath.Join(githubDir(t), "workflows")
	for _, name := range []string{"release.yml", "cleanup-releases.yml"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s must not exist -- releases and retention go through App Registry", name)
		}
	}
}

// TestReleaseV2IsMachineOnly ensures the sole release workflow stays
// dispatchable only by the registry worker (not a human entry point) and
// keeps its own concurrency group.
func TestReleaseV2IsMachineOnly(t *testing.T) {
	dir := githubDir(t)
	v2Path := filepath.Join("workflows", "release-v2.yml")
	v2 := decodeWorkflowIsolation(t, dir, v2Path)

	if v2.Concurrency.Group == "" {
		t.Fatal("release-v2.yml: no concurrency.group found -- did the file move or get restructured?")
	}
	if len(v2.Triggers) == 0 {
		t.Fatal("release-v2.yml: no triggers found under `on:` -- did the file move or get restructured?")
	}
	for _, e := range v2.Triggers {
		if e != "workflow_dispatch" {
			t.Errorf("release-v2.yml declares trigger %q -- it must only be dispatched by App Registry", e)
		}
	}
	if !requiresBotIdentity(t, dir, v2Path) {
		t.Error("release-v2.yml has no bot-identity gate on github.triggering_actor -- it would be an open human entry point")
	}
}
