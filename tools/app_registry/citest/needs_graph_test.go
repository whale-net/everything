package citest

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type graphJob struct {
	Needs any    `yaml:"needs"`
	If    string `yaml:"if"`
}

type graphWorkflow struct {
	Jobs map[string]graphJob `yaml:"jobs"`
}

func parseGraph(data []byte) (graphWorkflow, error) {
	var w graphWorkflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		return w, err
	}
	return w, nil
}

func needsOf(j graphJob) []string {
	switch n := j.Needs.(type) {
	case string:
		return []string{n}
	case []any:
		var out []string
		for _, v := range n {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// checkNeedsGraph reports dangling needs references and cycles.
func checkNeedsGraph(w graphWorkflow) []string {
	var problems []string
	names := make([]string, 0, len(w.Jobs))
	for n := range w.Jobs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, d := range needsOf(w.Jobs[n]) {
			if _, ok := w.Jobs[d]; !ok {
				problems = append(problems, fmt.Sprintf("job %q needs undefined job %q", n, d))
			}
		}
	}
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var visit func(n string, path []string)
	visit = func(n string, path []string) {
		switch state[n] {
		case done:
			return
		case visiting:
			problems = append(problems, "needs cycle: "+strings.Join(append(path, n), " -> "))
			return
		}
		state[n] = visiting
		for _, d := range needsOf(w.Jobs[n]) {
			if _, ok := w.Jobs[d]; ok {
				visit(d, append(path, n))
			}
		}
		state[n] = done
	}
	for _, n := range names {
		visit(n, nil)
	}
	return problems
}

func TestWorkflowNeedsGraphDetectsDanglingAndCycle(t *testing.T) {
	dangling := "jobs:\n  a:\n    needs: [missing]\n  b: {}\n"
	cycle := "jobs:\n  a:\n    needs: [b]\n  b:\n    needs: [a]\n"
	ok := "jobs:\n  a: {}\n  b:\n    needs: a\n"
	for name, tc := range map[string]struct {
		yaml    string
		wantBad bool
	}{"dangling": {dangling, true}, "cycle": {cycle, true}, "ok": {ok, false}} {
		w, err := parseGraph([]byte(tc.yaml))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := len(checkNeedsGraph(w)) > 0; got != tc.wantBad {
			t.Errorf("%s: problems=%v, want bad=%v", name, checkNeedsGraph(w), tc.wantBad)
		}
	}
}

func TestReleaseWorkflowsNeedsGraphValid(t *testing.T) {
	for _, f := range []string{"release-v2.yml", "release-firmware.yml"} {
		data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", f))
		if err != nil {
			t.Fatal(err)
		}
		w, err := parseGraph(data)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		if len(w.Jobs) == 0 {
			t.Fatalf("%s has no jobs", f)
		}
		for _, p := range checkNeedsGraph(w) {
			t.Errorf("%s: %s", f, p)
		}
	}
}

func TestNotifyTemporalNeedsFirmwareAndRunsAlways(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-v2.yml"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := parseGraph(data)
	if err != nil {
		t.Fatal(err)
	}
	fw, ok := w.Jobs["build-firmware"]
	if !ok {
		t.Fatal("no build-firmware job")
	}
	if !strings.Contains(fw.If, "firmware-matrix != ''") {
		t.Errorf("build-firmware must skip on an empty firmware matrix, if=%q", fw.If)
	}
	n, ok := w.Jobs["notify-temporal"]
	if !ok {
		t.Fatal("no notify-temporal job")
	}
	found := false
	for _, d := range needsOf(n) {
		found = found || d == "build-firmware"
	}
	if !found {
		t.Errorf("notify-temporal must need build-firmware, needs=%v", needsOf(n))
	}
	if !strings.Contains(n.If, "always()") {
		t.Errorf("notify-temporal must run with always(), if=%q", n.If)
	}
}

type callerJob struct {
	Uses  string         `yaml:"uses"`
	Needs any            `yaml:"needs"`
	With  map[string]any `yaml:"with"`
}

// TestReleaseV2CallsFirmwareWorkflow pins the in-run sign/publish call.
func TestReleaseV2CallsFirmwareWorkflow(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-v2.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		On   map[string]any       `yaml:"on"`
		Jobs map[string]callerJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.On) != 1 || w.On["workflow_dispatch"] == nil {
		t.Errorf("release-v2 must keep workflow_dispatch as its only trigger, got %v", w.On)
	}
	var callers []string
	for name, j := range w.Jobs {
		if j.Uses == "./.github/workflows/release-firmware.yml" {
			callers = append(callers, name)
			for _, in := range []string{"app", "channel", "build_number", "git_commit", "image_artifact", "hardware_target"} {
				if v, ok := j.With[in]; !ok || v == "" {
					t.Errorf("%s: input %q not passed", name, in)
				}
			}
			needs := needsOf(graphJob{Needs: j.Needs})
			if !strings.Contains(strings.Join(needs, ","), "build-firmware") {
				t.Errorf("%s must need build-firmware, needs=%v", name, needs)
			}
		}
	}
	if len(callers) != 1 {
		t.Fatalf("want exactly one job using release-firmware.yml, got %v", callers)
	}
	n := w.Jobs["notify-temporal"]
	if !strings.Contains(strings.Join(needsOf(graphJob{Needs: n.Needs}), ","), callers[0]) {
		t.Errorf("notify-temporal must need %s", callers[0])
	}
	// No step dispatches a firmware workflow separately.
	if strings.Contains(string(data), "workflows/release-firmware.yml/dispatches") ||
		strings.Contains(string(data), "gh workflow run release-firmware") {
		t.Error("release-v2 must not dispatch release-firmware.yml")
	}
}

func TestDeployDocNamesWaitLimitOwner(t *testing.T) {
	for _, p := range []string{"tools/app_registry/DEPLOY.md", "../DEPLOY.md", "DEPLOY.md"} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		s := string(b)
		if !strings.Contains(s, "repository administrator configures") || !strings.Contains(s, "30-day") {
			t.Error("DEPLOY.md must name the wait-limit owner and the 30-day default")
		}
		return
	}
	t.Fatal("DEPLOY.md not found; check the data dependency")
}

// TestDevFirmwareNeverReachesSigning pins that the caller of the
// Environment-bound sign job excludes the dev channel at both levels.
func TestDevFirmwareNeverReachesSigning(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-v2.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Uses     string `yaml:"uses"`
			If       string `yaml:"if"`
			Strategy struct {
				Matrix string `yaml:"matrix"`
			} `yaml:"strategy"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	caller, ok := w.Jobs["release-firmware"]
	if !ok || caller.Uses != "./.github/workflows/release-firmware.yml" {
		t.Fatalf("release-firmware caller missing: %+v", caller)
	}
	if !strings.Contains(caller.If, "firmware-sign-matrix != ''") {
		t.Errorf("caller must skip when the prod-only sign matrix is empty, if=%q", caller.If)
	}
	if !strings.Contains(caller.Strategy.Matrix, "firmware-sign-matrix") || strings.Contains(caller.Strategy.Matrix, "outputs.firmware-matrix") {
		t.Errorf("caller must iterate the prod-only sign matrix, got %q", caller.Strategy.Matrix)
	}

	rf, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Jobs map[string]struct {
			If          string `yaml:"if"`
			Environment any    `yaml:"environment"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(rf, &f); err != nil {
		t.Fatal(err)
	}
	for name, j := range f.Jobs {
		if (j.Environment != nil || name == "publish" || name == "report-awaiting") && !strings.Contains(j.If, "inputs.channel != 'dev'") {
			t.Errorf("release-firmware.yml job %q must exclude channel dev, if=%q", name, j.If)
		}
	}
	if f.Jobs["sign"].Environment != "firmware-signing" {
		t.Errorf("sign job must bind firmware-signing, got %v", f.Jobs["sign"].Environment)
	}
}
