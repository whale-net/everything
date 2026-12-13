package envlayers

import (
	"strings"
	"testing"
)

func TestResolvePrecedence(t *testing.T) {
	got, err := Resolve([]Layer{
		{Source: GameDefault, Contents: []string{"BASE_ONLY=base\nBASE_TMPL=base\nALL=base"}},
		{Source: Config, Template: map[string]string{"BASE_TMPL": "tmpl", "TMPL_GC": "tmpl", "ALL": "tmpl"}, Contents: []string{"TMPL_GC=gc\nGC_SGC=gc\nALL=gc"}},
		{Source: DeploymentOverride, Contents: []string{"GC_SGC=sgc\nALL=sgc"}},
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := map[string]Entry{
		"BASE_ONLY": {"base", GameDefault},
		"BASE_TMPL": {"tmpl", Config},
		"TMPL_GC":   {"gc", Config},
		"GC_SGC":    {"sgc", DeploymentOverride},
		"ALL":       {"sgc", DeploymentOverride},
	}
	if len(got) != len(want) {
		t.Errorf("got %d entries, want %d: %v", len(got), len(want), got)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %+v, want %+v", k, got[k], w)
		}
	}
}

func TestResolveBaseOnlyReportsGameDefault(t *testing.T) {
	got, err := Resolve([]Layer{
		{Source: GameDefault, Contents: []string{"SERVER_NAME=default"}},
		{Source: Config, Template: map[string]string{"OTHER": "x"}},
		{Source: DeploymentOverride},
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if e := got["SERVER_NAME"]; e.Value != "default" || e.Source != GameDefault {
		t.Errorf("SERVER_NAME = %+v, want {default game_default}", e)
	}
}

func TestResolveEachLayerBeatsTheOneBelow(t *testing.T) {
	cases := []struct {
		name   string
		layers []Layer
		want   Entry
	}{
		{"config template beats base", []Layer{
			{Source: GameDefault, Contents: []string{"K=base"}},
			{Source: Config, Template: map[string]string{"K": "tmpl"}},
		}, Entry{"tmpl", Config}},
		{"config patch beats config template", []Layer{
			{Source: GameDefault, Contents: []string{"K=base"}},
			{Source: Config, Template: map[string]string{"K": "tmpl"}, Contents: []string{"K=gc"}},
		}, Entry{"gc", Config}},
		{"deployment patch beats config patch", []Layer{
			{Source: GameDefault, Contents: []string{"K=base"}},
			{Source: Config, Template: map[string]string{"K": "tmpl"}, Contents: []string{"K=gc"}},
			{Source: DeploymentOverride, Contents: []string{"K=sgc"}},
		}, Entry{"sgc", DeploymentOverride}},
		{"later patch within a layer wins", []Layer{
			{Source: Config, Contents: []string{"K=first", "K=second"}},
		}, Entry{"second", Config}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Resolve(tc.layers)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got["K"] != tc.want {
				t.Errorf("K = %+v, want %+v", got["K"], tc.want)
			}
		})
	}
}

func TestResolveInvalidLine(t *testing.T) {
	for _, bad := range []string{"NO_EQUALS", "=value"} {
		_, err := Resolve([]Layer{{Source: Config, Contents: []string{bad}}})
		if err == nil || !strings.Contains(err.Error(), "KEY=VALUE") {
			t.Errorf("%q: expected KEY=VALUE error, got %v", bad, err)
		}
	}
}

func TestParsePropertiesSkipsBlankAndComments(t *testing.T) {
	got, err := ParseProperties("# c\n\n A = 1 \nB=x=y\n")
	if err != nil {
		t.Fatalf("ParseProperties: %v", err)
	}
	want := [][2]string{{"A", "1"}, {"B", "x=y"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestValues(t *testing.T) {
	v := Values(map[string]Entry{"A": {"1", GameDefault}})
	if len(v) != 1 || v["A"] != "1" {
		t.Errorf("Values = %v", v)
	}
}
