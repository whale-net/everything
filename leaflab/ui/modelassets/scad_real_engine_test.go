package modelassets

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRealEngineRendersRealBundles drives openscad_worker.js against the
// pinned web engine and the bundles the registry actually serves, in Node.
func TestRealEngineRendersRealBundles(t *testing.T) {
	node := findNodeBinary(t)
	script := findRealEngineScript(t)

	work := t.TempDir()
	assets := filepath.Join(work, "assets")
	stls := filepath.Join(work, "stls")
	for _, dir := range []string{assets, stls} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	writeFile(t, filepath.Join(assets, "openscad.js"), engineJS)
	writeFile(t, filepath.Join(assets, "openscad.wasm"), engineWasm)
	writeFile(t, filepath.Join(work, "openscad_worker.js"), openscadWorkerJS)
	writeFile(t, filepath.Join(work, "package.json"), []byte("{\"type\":\"module\"}\n"))

	scriptBytes, err := os.ReadFile(script)
	require.NoError(t, err)
	writeFile(t, filepath.Join(work, "real_engine_test.mjs"), scriptBytes)

	bundleCount := 0
	for _, asset := range scadBundleAssets() {
		writeFile(t, filepath.Join(assets, asset.Name), asset.Data)
		bundleCount++
	}
	require.Greater(t, bundleCount, 0)

	stlCount := 0
	for _, asset := range All() {
		if strings.HasSuffix(asset.Name, ".stl") {
			writeFile(t, filepath.Join(stls, asset.Name), asset.Data)
			stlCount++
		}
	}
	require.Greater(t, stlCount, 0)

	cmd := exec.Command(node, filepath.Join(work, "real_engine_test.mjs"))
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "WORK_DIR="+work)
	out, err := cmd.CombinedOutput()
	t.Logf("real engine test output:\n%s", out)
	require.NoErrorf(t, err, "real engine node test failed: %v", err)
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, data, 0o644))
}

// findNodeBinary locates the pinned Node runfile under the test's runfiles,
// falling back to node on PATH when run outside Bazel.
func findNodeBinary(t *testing.T) string {
	t.Helper()
	if dir := os.Getenv("TEST_SRCDIR"); dir != "" {
		var found string
		_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || found != "" {
				return nil
			}
			if entry.IsDir() || entry.Name() != "node" {
				return nil
			}
			info, statErr := entry.Info()
			if statErr == nil && info.Mode()&0o111 != 0 {
				found = path
				return fs.SkipAll
			}
			return nil
		})
		if found != "" {
			return found
		}
	}
	if path, err := exec.LookPath("node"); err == nil {
		return path
	}
	t.Fatal("pinned node binary not found in runfiles and node is not on PATH")
	return ""
}

func findRealEngineScript(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat("real_engine_test.mjs"); err == nil {
		abs, absErr := filepath.Abs("real_engine_test.mjs")
		if absErr == nil {
			return abs
		}
		return "real_engine_test.mjs"
	}
	if dir := os.Getenv("TEST_SRCDIR"); dir != "" {
		workspace := os.Getenv("TEST_WORKSPACE")
		candidate := filepath.Join(dir, workspace, "leaflab/ui/modelassets/real_engine_test.mjs")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		candidate := filepath.Join(filepath.Dir(file), "real_engine_test.mjs")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	t.Fatal("real_engine_test.mjs not found in runfiles")
	return ""
}
