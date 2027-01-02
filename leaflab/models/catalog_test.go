package models

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// catalogTestEnclosuresDir locates leaflab/enclosures via Bazel runfiles
// (staged relative to this test's package directory) or a plain go test cwd.
func catalogTestEnclosuresDir(t *testing.T) string {
	t.Helper()
	for _, c := range []string{
		"../../leaflab/enclosures",
		"leaflab/enclosures",
		"../enclosures",
	} {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	t.Fatal("could not locate leaflab/enclosures -- check the data dependencies in BUILD.bazel")
	return ""
}

type catalogTestScadObject struct {
	pkg  string // enclosure package directory name
	name string
	out  string // declared output file name relative to pkg
}

func catalogTestStripComment(line string) string {
	if i := strings.IndexByte(line, '#'); i >= 0 {
		line = line[:i]
	}
	return line
}

var (
	catalogTestNameRE = regexp.MustCompile(`name\s*=\s*"([^"]+)"`)
	catalogTestOutRE  = regexp.MustCompile(`out\s*=\s*"([^"]+)"`)
)

// catalogTestParseScadObjects extracts every scad_object(...) call in a
// BUILD.bazel body, ignoring comments.
func catalogTestParseScadObjects(t *testing.T, pkg string, src []byte) []catalogTestScadObject {
	t.Helper()
	text := catalogTestStripComment(string(src))
	var out []catalogTestScadObject
	for i := 0; i < len(text); {
		idx := strings.Index(text[i:], "scad_object")
		if idx < 0 {
			break
		}
		start := i + idx + len("scad_object")
		// Require the next non-space char to be '('.
		j := start
		for j < len(text) && (text[j] == ' ' || text[j] == '\t' || text[j] == '\n' || text[j] == '\r') {
			j++
		}
		if j >= len(text) || text[j] != '(' {
			i = start
			continue
		}
		depth := 0
		var block string
		k := j
		for ; k < len(text); k++ {
			switch text[k] {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 {
				block = text[j : k+1]
				k++
				break
			}
		}
		require.NotEmptyf(t, block, "%s/BUILD.bazel: unterminated scad_object call", pkg)
		name := ""
		if m := catalogTestNameRE.FindStringSubmatch(block); len(m) == 2 {
			name = m[1]
		}
		require.NotEmptyf(t, name, "%s/BUILD.bazel: scad_object without a name", pkg)
		outName := name + ".stl"
		if m := catalogTestOutRE.FindStringSubmatch(block); len(m) == 2 {
			outName = m[1]
		}
		out = append(out, catalogTestScadObject{pkg: pkg, name: name, out: outName})
		i = k
	}
	return out
}

// catalogTestDeclaredObjects scans every staged enclosure package and returns
// its scad_object declarations keyed by "<pkg>:<name>".
func catalogTestDeclaredObjects(t *testing.T, enclosuresDir string) map[string]catalogTestScadObject {
	t.Helper()
	entries, err := os.ReadDir(enclosuresDir)
	require.NoError(t, err)
	decls := map[string]catalogTestScadObject{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pkg := e.Name()
		buildPath := filepath.Join(enclosuresDir, pkg, "BUILD.bazel")
		src, err := os.ReadFile(buildPath)
		require.NoErrorf(t, err, "enclosure package %q has no staged BUILD.bazel", pkg)
		for _, decl := range catalogTestParseScadObjects(t, pkg, src) {
			key := decl.pkg + ":" + decl.name
			require.NotContainsf(t, decls, key, "duplicate scad_object %s", key)
			decls[key] = decl
		}
	}
	return decls
}

// TestCatalogueMatchesEnclosureScadObjects pins the catalogue inventory to the
// scad_object targets declared in every leaflab/enclosures package: a new
// model or enclosure without a catalogue entry fails here.
func TestCatalogueMatchesEnclosureScadObjects(t *testing.T) {
	enclosuresDir := catalogTestEnclosuresDir(t)
	decls := catalogTestDeclaredObjects(t, enclosuresDir)

	var want []string
	for _, d := range decls {
		want = append(want, d.name)
	}
	sort.Strings(want)

	var got []string
	seen := map[string]bool{}
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			require.Falsef(t, seen[m.ID], "duplicate catalogue id %q", m.ID)
			seen[m.ID] = true
			got = append(got, m.ID)
		}
	}
	sort.Strings(got)

	assert.Equalf(t, want, got, "catalogue ids must equal scad_object target names across leaflab/enclosures")

	for key, d := range decls {
		m, ok := ByID(d.name)
		require.Truef(t, ok, "scad_object %s is not catalogued", key)
		assert.Equalf(t, d.pkg, m.Enclosure, "catalogue Enclosure for %s", d.name)
		assert.Equalf(t, path.Join(d.pkg, d.name+".scad"), m.ScriptPath, "catalogue ScriptPath for %s", d.name)
	}
}

func TestCatalogueDisplayFields(t *testing.T) {
	encs := Enclosures()
	require.NotEmpty(t, encs)

	// Stable order across calls.
	again := Enclosures()
	require.Equal(t, encs, again, "Enclosures() must return a stable order")

	encSeen := map[string]bool{}
	for _, enc := range encs {
		require.NotEmptyf(t, enc.ID, "enclosure ID")
		require.Falsef(t, encSeen[enc.ID], "duplicate enclosure %q", enc.ID)
		encSeen[enc.ID] = true
		require.NotEmptyf(t, enc.Name, "enclosure %s Name", enc.ID)
		require.NotEmptyf(t, enc.Holds, "enclosure %s Holds", enc.ID)
		require.NotEmptyf(t, enc.Models, "enclosure %s has no models", enc.ID)

		for _, m := range enc.Models {
			assert.Equalf(t, enc.ID, m.Enclosure, "model %s Enclosure", m.ID)
			assert.NotEmptyf(t, m.ID, "model ID")
			assert.NotEmptyf(t, m.Name, "model %s Name", m.ID)
			assert.NotEmptyf(t, m.Description, "model %s Description", m.ID)
			assert.NotEmptyf(t, m.Quantity, "model %s Quantity", m.ID)
			assert.NotEmptyf(t, m.Orientation, "model %s Orientation", m.ID)
			assert.NotEmptyf(t, m.Supports, "model %s Supports", m.ID)
			assert.NotEmptyf(t, m.Material, "model %s Material", m.ID)
			assert.NotEmptyf(t, m.ScriptPath, "model %s ScriptPath", m.ID)
			assert.NotEmptyf(t, m.Hardware, "model %s Hardware should list hardware or None", m.ID)
			for _, hw := range m.Hardware {
				assert.NotEmptyf(t, strings.TrimSpace(hw), "model %s has an empty Hardware entry", m.ID)
			}
			assert.Equalf(t, fmt.Sprintf("leaflab-%s.stl", m.ID), STLFileName(m.ID), "STLFileName(%q)", m.ID)

			got, ok := ByID(m.ID)
			require.Truef(t, ok, "ByID(%q)", m.ID)
			assert.Equal(t, m, got, "ByID(%q) mismatch", m.ID)
		}
	}

	_, ok := ByID("catalog-test-no-such-model")
	assert.False(t, ok, "ByID must reject unknown ids")
	_, ok = STL("catalog-test-no-such-model")
	assert.False(t, ok, "STL must reject unknown ids")

	// Facts the catalogue encodes for the current enclosure set.
	assert.Equal(t, []string{"breakout_box", "breakout_carrier", "sensor_hub", "smart_pot"},
		[]string{encs[0].ID, encs[1].ID, encs[2].ID, encs[3].ID})

	perfboard, ok := ByID("perfboard")
	require.True(t, ok)
	assert.True(t, perfboard.Reference, "perfboard is a reference model, not a printed part")
	assert.NotEmpty(t, perfboard.QuantityNote)

	hubBody, ok := ByID("hub_body")
	require.True(t, ok)
	hubTerminal, ok := ByID("hub_body_terminal")
	require.True(t, ok)
	assert.True(t, hubBody.Alternative, "hub_body and hub_body_terminal are alternatives")
	assert.True(t, hubTerminal.Alternative, "hub_body and hub_body_terminal are alternatives")

	feet, ok := ByID("feet")
	require.True(t, ok)
	assert.NotEmpty(t, feet.QuantityNote, "feet is optional and the file holds all four")

	portBlank, ok := ByID("port_blank")
	require.True(t, ok)
	assert.NotEmpty(t, portBlank.QuantityNote, "port_blank quantity depends on unused ports")
}

func TestCatalogueFamiliesGroupLikeModels(t *testing.T) {
	want := map[string][]string{
		"breakout_box":     {"Mux", "Sensor"},
		"breakout_carrier": {"Board reference", "Carrier", "Accessories"},
		"sensor_hub":       {"Hub bodies", "Lids"},
		"smart_pot":        {"Shell", "Sensor box", "Port blanks", "Feet"},
	}
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			assert.NotEmptyf(t, m.Family, "model %s must belong to a family", m.ID)
		}
		families := enc.Families()
		require.Equal(t, families, enc.Families(), "enclosure %s families must be stable", enc.ID)
		var names []string
		var flat []string
		for _, family := range families {
			require.NotEmptyf(t, family.Name, "enclosure %s has an unnamed family", enc.ID)
			require.NotEmptyf(t, family.Models, "family %q in %s is empty", family.Name, enc.ID)
			names = append(names, family.Name)
			for _, m := range family.Models {
				flat = append(flat, m.ID)
			}
		}
		assert.Equalf(t, want[enc.ID], names, "enclosure %s family names", enc.ID)
		var ids []string
		for _, m := range enc.Models {
			ids = append(ids, m.ID)
		}
		assert.Equalf(t, ids, flat, "enclosure %s families must cover every model once in order", enc.ID)
	}
}

func TestPackagedSTLsMatchScadOutputsAndParse(t *testing.T) {
	enclosuresDir := catalogTestEnclosuresDir(t)
	decls := catalogTestDeclaredObjects(t, enclosuresDir)

	// Every declared scad_object output must exist, and no stray .stl (a
	// checked-in STL file) may sit in an enclosure package.
	expectedSTL := map[string]string{} // staged path -> scad_object key
	for key, d := range decls {
		staged := filepath.Join(enclosuresDir, d.pkg, d.out)
		expectedSTL[staged] = key
	}

	var foundSTL []string
	err := filepath.WalkDir(enclosuresDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.EqualFold(filepath.Ext(p), ".stl") {
			foundSTL = append(foundSTL, p)
		}
		return nil
	})
	require.NoError(t, err)
	sort.Strings(foundSTL)

	var wantSTL []string
	for p := range expectedSTL {
		wantSTL = append(wantSTL, p)
	}
	sort.Strings(wantSTL)
	assert.Equalf(t, wantSTL, foundSTL, "STL files under leaflab/enclosures must be declared scad_object outputs, not checked-in files")

	models := 0
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			models++
			t.Run(m.ID, func(t *testing.T) {
				data, ok := STL(m.ID)
				require.Truef(t, ok, "STL(%q) missing", m.ID)
				require.NotEmpty(t, data)

				facets, err := catalogTestParseSTL(data)
				require.NoErrorf(t, err, "packaged STL for %s does not parse", m.ID)
				assert.Greaterf(t, facets, 0, "packaged STL for %s has no facets", m.ID)

				var decl catalogTestScadObject
				for _, d := range decls {
					if d.name == m.ID {
						decl = d
						break
					}
				}
				require.NotEmptyf(t, decl.name, "model %s has no scad_object declaration", m.ID)

				stagedPath := filepath.Join(enclosuresDir, decl.pkg, decl.out)
				outBytes, err := os.ReadFile(stagedPath)
				require.NoErrorf(t, err, "scad_object output %s", stagedPath)
				assert.Equalf(t, outBytes, data, "packaged STL for %s must be the scad_object output %s", m.ID, decl.out)
			})
		}
	}
	assert.Equal(t, 17, models)
}

var (
	catalogTestIncludeRE = regexp.MustCompile(`(?m)^\s*(?:include|use)\s*<([^<>]+)>`)
	catalogTestCommentRE = regexp.MustCompile(`(?m)//.*$`)
)

// catalogTestScriptIncludes returns the clean paths (relative to Scripts()
// root) of every include/use target in a script body.
func catalogTestScriptIncludes(t *testing.T, scriptPath string, body []byte) []string {
	t.Helper()
	clean := catalogTestCommentRE.ReplaceAll(body, nil)
	var out []string
	for _, m := range catalogTestIncludeRE.FindAllStringSubmatch(string(clean), -1) {
		target := m[1]
		require.Falsef(t, strings.HasPrefix(target, "/"), "%s: absolute include %q", scriptPath, target)
		out = append(out, path.Clean(path.Join(path.Dir(scriptPath), target)))
	}
	return out
}

// TestPackagedScriptsCompleteResolveAndMatchSource checks that the packaged
// .scad tree equals the catalogued scripts plus their transitive libraries,
// that every script matches its repo source byte-for-byte, and that every
// include/use resolves inside Scripts().
func TestPackagedScriptsCompleteResolveAndMatchSource(t *testing.T) {
	enclosuresDir := catalogTestEnclosuresDir(t)
	scripts := Scripts()

	packaged := map[string][]byte{}
	err := fs.WalkDir(scripts, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, readErr := fs.ReadFile(scripts, p)
		if readErr != nil {
			return readErr
		}
		packaged[p] = data
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, packaged)

	includesOf := map[string][]string{}
	for p, data := range packaged {
		includesOf[p] = catalogTestScriptIncludes(t, p, data)
	}

	// Transitive dependency closure inside Scripts().
	closure := func(start string) []string {
		seen := map[string]bool{start: true}
		queue := []string{start}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, inc := range includesOf[cur] {
				if !seen[inc] {
					seen[inc] = true
					queue = append(queue, inc)
				}
			}
		}
		delete(seen, start)
		var out []string
		for p := range seen {
			out = append(out, p)
		}
		sort.Strings(out)
		return out
	}

	expected := map[string]bool{}
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			_, ok := packaged[m.ScriptPath]
			require.Truef(t, ok, "model %s script %s is not packaged", m.ID, m.ScriptPath)

			gotDeps := closure(m.ScriptPath)
			wantDeps := append([]string(nil), m.ScriptDeps...)
			sort.Strings(wantDeps)
			assert.Equalf(t, wantDeps, gotDeps, "model %s ScriptDeps must equal transitive includes of %s", m.ID, m.ScriptPath)

			expected[m.ScriptPath] = true
			for _, dep := range m.ScriptDeps {
				_, ok := packaged[dep]
				assert.Truef(t, ok, "model %s dependency %s is not packaged", m.ID, dep)
				expected[dep] = true
			}
		}
	}

	var gotPaths, wantPaths []string
	for p := range packaged {
		gotPaths = append(gotPaths, p)
	}
	for p := range expected {
		wantPaths = append(wantPaths, p)
	}
	sort.Strings(gotPaths)
	sort.Strings(wantPaths)
	assert.Equalf(t, wantPaths, gotPaths, "packaged script tree must be exactly the catalogued models and their libraries")

	for p, data := range packaged {
		// Packaged bytes match the repo source.
		srcPath := filepath.Join(enclosuresDir, filepath.FromSlash(p))
		src, err := os.ReadFile(srcPath)
		require.NoErrorf(t, err, "packaged script %s has no repo source at %s", p, srcPath)
		assert.Equalf(t, string(src), string(data), "packaged script %s must equal its repo source", p)

		// Every include/use resolves inside Scripts().
		for _, inc := range includesOf[p] {
			_, err := fs.Stat(scripts, inc)
			assert.NoErrorf(t, err, "%s includes/uses <%s> which does not resolve inside Scripts()", p, inc)
		}
	}

	// A nonexistent script must not exist in Scripts().
	_, err = fs.Stat(scripts, "catalog-test-no-such-model.scad")
	assert.Error(t, err)
}

// catalogTestParseSTL accepts ASCII and binary STL files and returns the
// facet count after validating that every coordinate is finite.
func catalogTestParseSTL(data []byte) (int, error) {
	if bytes.Contains(data, []byte("facet normal")) {
		return catalogTestParseASCIISTL(data)
	}
	return catalogTestParseBinarySTL(data)
}

func catalogTestParseASCIISTL(data []byte) (int, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)

	var (
		sawSolid    bool
		sawEndSolid bool
		inFacet     bool
		inLoop      bool
		loopVerts   int
		facets      int
	)
	parseFinite := func(s string) error {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return err
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("non-finite value %q", s)
		}
		return nil
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		switch fields[0] {
		case "solid":
			if sawSolid {
				return 0, fmt.Errorf("duplicate solid header")
			}
			sawSolid = true
		case "endsolid":
			sawEndSolid = true
		case "facet":
			if !sawSolid || sawEndSolid {
				return 0, fmt.Errorf("facet outside solid")
			}
			if len(fields) != 5 || fields[1] != "normal" {
				return 0, fmt.Errorf("malformed facet line %q", line)
			}
			for _, f := range fields[2:] {
				if err := parseFinite(f); err != nil {
					return 0, fmt.Errorf("facet normal: %w", err)
				}
			}
			if inFacet {
				return 0, fmt.Errorf("nested facet")
			}
			inFacet = true
			loopVerts = 0
		case "outer":
			if len(fields) != 2 || fields[1] != "loop" || !inFacet || inLoop {
				return 0, fmt.Errorf("malformed outer loop line %q", line)
			}
			inLoop = true
		case "vertex":
			if len(fields) != 4 || !inLoop {
				return 0, fmt.Errorf("malformed vertex line %q", line)
			}
			for _, f := range fields[1:] {
				if err := parseFinite(f); err != nil {
					return 0, fmt.Errorf("vertex: %w", err)
				}
			}
			loopVerts++
		case "endloop":
			if !inLoop || loopVerts != 3 {
				return 0, fmt.Errorf("endloop with %d vertices", loopVerts)
			}
			inLoop = false
		case "endfacet":
			if !inFacet || inLoop {
				return 0, fmt.Errorf("malformed endfacet")
			}
			inFacet = false
			facets++
		default:
			return 0, fmt.Errorf("unexpected STL line %q", line)
		}
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	if !sawSolid || !sawEndSolid || inFacet || inLoop {
		return 0, fmt.Errorf("incomplete ASCII STL")
	}
	if facets == 0 {
		return 0, fmt.Errorf("STL has no facets")
	}
	return facets, nil
}

func catalogTestParseBinarySTL(data []byte) (int, error) {
	if len(data) < 84 {
		return 0, fmt.Errorf("binary STL shorter than header")
	}
	n := int(binary.LittleEndian.Uint32(data[80:84]))
	if n <= 0 {
		return 0, fmt.Errorf("STL has no facets")
	}
	if len(data) != 84+50*n {
		return 0, fmt.Errorf("binary STL length %d does not match %d facets", len(data), n)
	}
	for i := 0; i < n; i++ {
		base := 84 + 50*i
		for j := 0; j < 12; j++ {
			v := math.Float32frombits(binary.LittleEndian.Uint32(data[base+4*j : base+4*j+4]))
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return 0, fmt.Errorf("facet %d has non-finite value", i)
			}
		}
	}
	return n, nil
}
