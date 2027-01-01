package main

import (
	"archive/tar"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func modelCustomizationRunfile(t *testing.T, rel string) string {
	t.Helper()
	srcdir := os.Getenv("TEST_SRCDIR")
	workspace := os.Getenv("TEST_WORKSPACE")
	require.NotEmpty(t, srcdir, "TEST_SRCDIR must be set; run with bazel test")
	require.NotEmpty(t, workspace, "TEST_WORKSPACE must be set; run with bazel test")
	return filepath.Join(srcdir, workspace, rel)
}

func TestModelCustomizationNFRServicesAddNoRenderEndpointOrJobQueue(t *testing.T) {
	app := accessInventoryApp(t)
	rec := &routePatternRecorder{}
	app.setupRoutes(rec)
	require.NotEmpty(t, rec.patterns)

	var modelRoutes []string
	for _, pattern := range rec.patterns {
		lower := strings.ToLower(pattern)
		for _, forbidden := range []string{"render", "job", "queue", "customiz", "openscad", "scad", "parameter"} {
			assert.NotContains(t, lower, forbidden, "route %q adds a server render/job path", pattern)
		}
		if strings.Contains(lower, "/models") {
			modelRoutes = append(modelRoutes, pattern)
			assert.True(t, strings.HasPrefix(pattern, "GET "), "model route %q must be read-only", pattern)
		}
	}
	assert.ElementsMatch(t, []string{
		"GET /models",
		"GET /models/{id}",
		"GET /models/assets/{version}/{name}",
		"GET /models/licences",
	}, modelRoutes, "model page routes must stay the read-only page and asset routes")
}

func TestModelCustomizationNFRServiceImageLayersHoldOnlyLicenceText(t *testing.T) {
	for _, tarName := range []string{"engine_licences_tar.tar", "third_party_licences_tar.tar"} {
		path := modelCustomizationRunfile(t, filepath.Join("leaflab", "ui", tarName))
		f, err := os.Open(path)
		require.NoError(t, err, "open image tar %s", tarName)
		tr := tar.NewReader(f)
		files := 0
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			files += 1
			base := strings.ToLower(filepath.Base(hdr.Name))
			for _, tool := range []string{"node", "nodejs", "openscad", "openscad-cli"} {
				assert.NotEqual(t, tool, base, "%s: image layer ships executable %q", tarName, hdr.Name)
			}
			assert.True(t, strings.HasSuffix(hdr.Name, ".txt") || strings.HasSuffix(hdr.Name, "/SOURCE"),
				"%s: image layer file %q is not licence text", tarName, hdr.Name)
			assert.Zero(t, hdr.Mode&0o111, "%s: image layer entry %q is executable", tarName, hdr.Name)
			head := make([]byte, 4)
			n, err := io.ReadFull(tr, head)
			if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
				require.NoError(t, err)
			}
			head = head[:n]
			assert.NotEqual(t, "\x7fELF", string(head), "%s: %q is an ELF binary", tarName, hdr.Name)
			assert.NotEqual(t, "\x00asm", string(head), "%s: %q is a wasm binary", tarName, hdr.Name)
		}
		require.NoError(t, f.Close())
		assert.Positive(t, files, "%s must contain licence files", tarName)
	}
	assert.LessOrEqual(t, strings.Count(modelCustomizationServiceBuild(t), "additional_tars"), 1,
		"leaflab-ui image adds only licence text layers")
}

func modelCustomizationServiceBuild(t *testing.T) string {
	t.Helper()
	path := modelCustomizationRunfile(t, filepath.Join("leaflab", "ui", "BUILD.bazel"))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// starlarkRuleBlocks returns top-level rule/macro blocks named by their call.
func starlarkRuleBlocks(src string) [][2]string {
	lines := strings.Split(src, "\n")
	var blocks [][2]string
	ruleRe := regexp.MustCompile(`^([a-z_][a-z0-9_]*)\s*\(`)
	for i := 0; i < len(lines); i++ {
		match := ruleRe.FindStringSubmatch(lines[i])
		if match == nil {
			continue
		}
		start := i
		for i < len(lines) && lines[i] != ")" {
			i += 1
		}
		blocks = append(blocks, [2]string{match[1], strings.Join(lines[start:i], "\n")})
	}
	return blocks
}

func TestModelCustomizationNFRServiceImagesHaveNoNodeOrNativeOpenSCAD(t *testing.T) {
	serviceBuilds := []string{
		"leaflab/ui/BUILD.bazel",
		"leaflab/api/BUILD.bazel",
		"leaflab/processor/BUILD.bazel",
		"leaflab/deviceapi/BUILD.bazel",
		"leaflab/mcp/BUILD.bazel",
		"leaflab/emulator/BUILD.bazel",
		"leaflab/migrate/BUILD.bazel",
		"leaflab/sensorboard/BUILD.bazel",
	}
	for _, rel := range serviceBuilds {
		data, err := os.ReadFile(modelCustomizationRunfile(t, filepath.FromSlash(rel)))
		require.NoError(t, err, "read %s", rel)
		text := string(data)
		for _, forbidden := range []string{"node_bin", "@openscad_web_wasm", "//tools/openscad", "nodejs", "openscad_bin"} {
			assert.NotContains(t, text, forbidden, "%s must not depend on Node or native OpenSCAD (%s)", rel, forbidden)
		}
	}

	// The browser engine is only a served asset: modelassets embeds the wasm/js
	// pair in genrules, and node_bin appears only in sh_test rules.
	modelassetsBuild, err := os.ReadFile(modelCustomizationRunfile(t, filepath.Join("leaflab", "ui", "modelassets", "BUILD.bazel")))
	require.NoError(t, err)
	rules := starlarkRuleBlocks(string(modelassetsBuild))
	sawEngineAsset := false
	for _, rule := range rules {
		kind, body := rule[0], rule[1]
		switch {
		case strings.Contains(body, "node_bin"):
			assert.Contains(t, []string{"sh_test", "go_test"}, kind, "node_bin must stay confined to tests, found in %s", kind)
		case strings.Contains(body, "@openscad_web_wasm"):
			assert.Contains(t, []string{"genrule", "filegroup", "sh_test"}, kind, "engine source used outside an asset genrule: %s", kind)
			if strings.Contains(body, `name = "openscad_engine_js"`) || strings.Contains(body, `name = "openscad_engine_wasm"`) {
				sawEngineAsset = true
			}
		}
	}
	assert.True(t, sawEngineAsset, "openscad.js/.wasm must be served assets generated for modelassets")
}

func TestModelCustomizationNFRServiceCodeNeverExecutesOpenSCADOrNode(t *testing.T) {
	roots := []string{
		modelCustomizationRunfile(t, filepath.Join("leaflab", "ui")),
		modelCustomizationRunfile(t, filepath.Join("leaflab", "ui", "modelassets")),
	}
	checked := 0
	err := filepath.WalkDir(roots[0], func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if strings.Contains(filepath.ToSlash(path), "/modelassets/") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(data)
		checked += 1
		for _, forbidden := range []string{"os/exec", "exec.Command", "syscall.Exec", "os.StartProcess"} {
			assert.NotContains(t, text, forbidden, "%s executes a subprocess (%s)", path, forbidden)
		}
		return nil
	})
	require.NoError(t, err)
	require.Positive(t, checked, "no leaflab/ui service sources were checked")

	engineFiles, err := filepath.Glob(filepath.Join(roots[1], "*.go"))
	require.NoError(t, err)
	require.NotEmpty(t, engineFiles, "modelassets sources must be present")
	for _, path := range engineFiles {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		text := string(data)
		for _, forbidden := range []string{"os/exec", "exec.Command", "syscall.Exec", "os.StartProcess"} {
			assert.NotContains(t, text, forbidden, "%s executes a subprocess (%s)", path, forbidden)
		}
	}
}
