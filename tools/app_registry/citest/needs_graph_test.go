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
