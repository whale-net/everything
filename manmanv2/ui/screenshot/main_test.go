package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseArgs(t *testing.T) {
	cases := map[string]struct {
		args    []string
		want    options
		wantErr string
	}{
		"key only":          {args: []string{"games"}, want: options{Key: "games"}},
		"key then out":      {args: []string{"games", "--out", "shots"}, want: options{Key: "games", Out: "shots"}},
		"out then key":      {args: []string{"--out=shots", "games"}, want: options{Key: "games", Out: "shots"}},
		"wireframes flag":   {args: []string{"games", "--wireframes", "wf"}, want: options{Key: "games", WireframeDir: "wf"}},
		"list":              {args: []string{"--list"}, want: options{List: true}},
		"no key":            {args: nil, wantErr: "usage"},
		"two keys":          {args: []string{"games", "games"}, wantErr: "usage"},
		"unknown key":       {args: []string{"nope"}, wantErr: `unknown page key "nope"`},
		"unknown flag":      {args: []string{"games", "--bogus"}, wantErr: "bogus"},
		"out missing value": {args: []string{"games", "--out"}, wantErr: "out"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := parseArgs(tc.args, io.Discard)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseArgs_UnknownKeyListsRegistered(t *testing.T) {
	_, err := parseArgs([]string{"nope"}, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "games")
}

func TestResolvePaths(t *testing.T) {
	t.Setenv("BUILD_WORKING_DIRECTORY", "/work/sub")
	t.Setenv("BUILD_WORKSPACE_DIRECTORY", "/work")

	o := options{Out: "shots"}
	resolvePaths(&o)
	assert.Equal(t, "/work/sub/shots", o.Out)
	assert.Equal(t, "/work/manmanv2/ui/design/wireframes-spa", o.WireframeDir)

	o = options{Out: "/abs", WireframeDir: "/wf"}
	resolvePaths(&o)
	assert.Equal(t, "/abs", o.Out)
	assert.Equal(t, "/wf", o.WireframeDir)

	o = options{}
	resolvePaths(&o)
	assert.Equal(t, filepath.Join(os.TempDir(), "manmanv2-screenshots"), o.Out)
}

func TestShotsFor_FourNamedPNGs(t *testing.T) {
	var files, paths []string
	for _, s := range ShotsFor("games") {
		files = append(files, s.File)
		paths = append(paths, s.Path)
	}
	assert.ElementsMatch(t, []string{
		"games-build-light.png", "games-build-night.png",
		"games-wireframe-light.png", "games-wireframe-night.png",
	}, files)
	assert.ElementsMatch(t, []string{"/build/light", "/build/night", "/wireframe/light", "/wireframe/night"}, paths)
}

func TestFindChrome(t *testing.T) {
	onPath := func(found ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			for _, f := range found {
				if f == name {
					return "/bin/" + name, nil
				}
			}
			return "", errors.New("not found")
		}
	}
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "CHROME_BIN" {
				return v
			}
			return ""
		}
	}

	got, err := findChrome(env("my-chrome"), onPath("my-chrome", "google-chrome"))
	require.NoError(t, err)
	assert.Equal(t, "/bin/my-chrome", got, "CHROME_BIN wins over PATH")

	_, err = findChrome(env("missing"), onPath("google-chrome"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CHROME_BIN")

	got, err = findChrome(env(""), onPath("chromium"))
	require.NoError(t, err)
	assert.Equal(t, "/bin/chromium", got)

	_, err = findChrome(env(""), onPath())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "set CHROME_BIN")
}

func TestRenderBuild_PinsTheme(t *testing.T) {
	f, _ := Lookup("games")
	doc, err := RenderBuild(f, "night")
	require.NoError(t, err)
	s := string(doc)
	assert.Equal(t, 1, strings.Count(s, "data-theme=\"night\">"), "opening <html> carries the theme")
	assert.Contains(t, s, `localStorage.setItem("htmxui-theme", "night")`)
	// The pin runs before the page's own theme bootstrap and the stylesheets.
	assert.Less(t, strings.Index(s, "htmxui-theme"), strings.Index(s, "daisyui"))
}

func writeWireframes(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "screens"), 0o755))
	files := map[string]string{
		"_shell.html":           `<nav>SHELL</nav><main><!-- wf:screen --></main>`,
		"screens/10-base.html":  `<!-- wf: name="base" title="Base" --><p>BASE BODY</p>`,
		"screens/11-layer.html": `<!-- wf: name="layer" title="Layer" parent="base" --><p>LAYER BODY</p>`,
	}
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	return dir
}

func TestRenderWireframe_BaseScreen(t *testing.T) {
	dir := writeWireframes(t)
	doc, err := RenderWireframe(dir, "10-base.html", "night")
	require.NoError(t, err)
	s := string(doc)
	assert.Contains(t, s, `<html lang="en" data-theme="night">`)
	assert.Contains(t, s, "<nav>SHELL</nav><main><p>BASE BODY</p></main>")
	assert.NotContains(t, s, "LAYER BODY")
	assert.NotContains(t, s, "wf:")
}

func TestRenderWireframe_LayerOverParent(t *testing.T) {
	dir := writeWireframes(t)
	doc, err := RenderWireframe(dir, "11-layer.html", "light")
	require.NoError(t, err)
	s := string(doc)
	assert.Less(t, strings.Index(s, "BASE BODY"), strings.Index(s, "LAYER BODY"))
	assert.Contains(t, s, `class="wf-panel"`)
	assert.Equal(t, 1, strings.Count(s, "SHELL"), "layers do not repeat the shell")
}

func TestRenderWireframe_MissingScreen(t *testing.T) {
	dir := writeWireframes(t)
	_, err := RenderWireframe(dir, "99-nope.html", "light")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "99-nope.html")
}
