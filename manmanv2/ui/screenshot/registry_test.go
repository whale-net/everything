package main

import (
	"testing"

	"github.com/a-h/templ"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func registerForTest(t *testing.T, f Fixture) {
	t.Helper()
	Register(f)
	t.Cleanup(func() { delete(fixtures, f.Key) })
}

func TestRegister_LookupAndSortedKeys(t *testing.T) {
	registerForTest(t, Fixture{Key: "zz-test", Wireframe: "99-test.html", Page: func() templ.Component { return templ.NopComponent }})
	registerForTest(t, Fixture{Key: "aa-test", Wireframe: "98-test.html", Page: func() templ.Component { return templ.NopComponent }})

	f, ok := Lookup("zz-test")
	require.True(t, ok)
	assert.Equal(t, "99-test.html", f.Wireframe)

	keys := Keys()
	assert.IsIncreasing(t, keys)
	assert.Contains(t, keys, "aa-test")
	assert.Contains(t, keys, "zz-test")
}

func TestRegister_DuplicatePanics(t *testing.T) {
	f := Fixture{Key: "dup-test", Wireframe: "99-test.html", Page: func() templ.Component { return templ.NopComponent }}
	registerForTest(t, f)
	assert.Panics(t, func() { Register(f) })
}

func TestRegister_InvalidFixturePanics(t *testing.T) {
	page := func() templ.Component { return templ.NopComponent }
	for name, f := range map[string]Fixture{
		"empty key":       {Key: "", Wireframe: "10-x.html", Page: page},
		"upper key":       {Key: "Games", Wireframe: "10-x.html", Page: page},
		"bare wireframe":  {Key: "x", Wireframe: "fleet.html", Page: page},
		"wireframe path":  {Key: "x", Wireframe: "screens/10-fleet.html", Page: page},
		"missing page fn": {Key: "x", Wireframe: "10-x.html"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Panics(t, func() { Register(f) })
			_, ok := Lookup(f.Key)
			assert.False(t, ok)
		})
	}
}

// Every registered fixture must render in both themes without a running
// stack, inside the workspace shell unless it is a standalone page.
func TestRegisteredFixtures_Render(t *testing.T) {
	require.NotEmpty(t, Keys())
	for _, k := range Keys() {
		f, _ := Lookup(k)
		for _, theme := range Themes {
			doc, err := RenderBuild(f, theme)
			require.NoError(t, err, "%s/%s", k, theme)
			s := string(doc)
			assert.Contains(t, s, `data-theme="`+theme+`"`, "%s/%s", k, theme)
			if f.Standalone {
				assert.NotContains(t, s, `drawer`, "%s/%s: standalone page in the workspace shell", k, theme)
			} else {
				assert.Contains(t, s, `drawer`, "%s/%s: workspace shell missing", k, theme)
			}
		}
	}
}

func TestGamesFixture_Registered(t *testing.T) {
	f, ok := Lookup("games")
	require.True(t, ok)
	assert.Equal(t, "10-fleet.html", f.Wireframe)
	doc, err := RenderBuild(f, "light")
	require.NoError(t, err)
	for _, want := range []string{"Valheim", "Enshrouded", "host-01", "Quick look"} {
		assert.Contains(t, string(doc), want)
	}
}
