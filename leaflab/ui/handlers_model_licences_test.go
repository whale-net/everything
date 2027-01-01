package main

import (
	"archive/tar"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/ui/modelassets"
)

func serveModelLicences(app *App) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	app.handleModelLicences(rec, httptest.NewRequest(http.MethodGet, "/models/licences", nil))
	return rec
}

func TestModelLicences_UnauthenticatedRefused(t *testing.T) {
	mux := browserFlashMuxWithOIDC(t)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/models/licences", nil))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/auth/login") {
		t.Fatalf("status = %d, Location = %q; want 303 to /auth/login", rec.Code, rec.Header().Get("Location"))
	}
}

func TestModelLicences_PageShowsEveryComponent(t *testing.T) {
	app := &App{}
	rec := serveModelLicences(app)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Equal(t, modelsCSP, rec.Header().Get("Content-Security-Policy"))

	body := rec.Body.String()
	for _, component := range modelassets.Components() {
		for _, want := range []string{
			component.Name,
			component.Version,
			component.LicenceName,
		} {
			assert.Contains(t, body, want, "page missing %q for %s", want, component.ID)
		}
	}

	assert.Contains(t, body, "GPL-3.0-or-later")
	assert.Contains(t, body, "NO WARRANTY")
	assert.Contains(t, body, "CGAL")
	assert.Contains(t, body, "OpenSCAD, unmodified upstream build")
	var engine modelassets.Component
	for _, component := range modelassets.Components() {
		if component.ID == "openscad-engine" {
			engine = component
		}
		for _, link := range component.SourceLinks {
			assert.Contains(t, body, link.URL, "page missing source link for %s", component.ID)
		}
	}
	require.NotEmpty(t, engine.ID)
	assert.Contains(t, body, engine.Version)
	assert.Contains(t, body, engine.SHA256)
	assert.Contains(t, body, engine.SHA256Subject, "page must say which artefact the engine sha256 hashes")
	assert.Contains(t, body, "served openscad.wasm sha256 "+engine.ServedWASMSHA256)
	assert.Contains(t, body, ">best-known<", "page must label the unpinned library versions best-known")
	assert.NotContains(t, body, "openscad-source.tar.gz", "page must not claim the retired source tarball")

	assert.NotContains(t, body, "javascript:")
	for _, inline := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)<style\b`),
		regexp.MustCompile(`(?i)\sstyle\s*=`),
		regexp.MustCompile(`(?i)\son[a-z]+\s*=`),
	} {
		assert.Empty(t, inline.FindString(body), "page contains inline markup")
	}
}

// unpinnedEngineLibraryIDs are the libraries the openscad-wasm Makefile at
// 225b86a01 clones from default branches; only these carry the best-known
// badge on /models/licences.
var unpinnedEngineLibraryIDs = []string{
	"cairo", "libffi", "eigen", "fontconfig", "freetype", "harfbuzz",
	"libexpat", "liblzma", "libzip", "zlib", "libxml2", "doubleconversion",
}

// licenceSection returns the rendered HTML for one licence card.
func licenceSection(t *testing.T, body, id string) string {
	t.Helper()
	marker := `id="licence-` + id + `"`
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("page missing licence card %q", id)
	}
	rest := body[start:]
	if end := strings.Index(rest[len(marker):], `<section `); end >= 0 {
		return rest[:len(marker)+end]
	}
	return rest
}

func TestModelLicences_BestKnownBadgeOnlyOnUnpinnedLibraries(t *testing.T) {
	app := &App{}
	rec := serveModelLicences(app)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	unpinned := map[string]bool{}
	for _, id := range unpinnedEngineLibraryIDs {
		unpinned[id] = true
	}
	assert.Equal(t, len(unpinnedEngineLibraryIDs), strings.Count(body, ">best-known<"), "one best-known badge per unpinned library, none elsewhere")

	for _, component := range modelassets.Components() {
		section := licenceSection(t, body, component.ID)
		if unpinned[component.ID] {
			want := regexp.MustCompile(`Version ` + regexp.QuoteMeta(component.Version) + `\s*<span[^>]*>best-known</span>`)
			assert.True(t, want.MatchString(section), "unpinned library %s must show best-known beside its version", component.ID)
			continue
		}
		assert.NotContains(t, section, "best-known", "pinned component %s must not carry the best-known badge", component.ID)
	}
}

func TestThirdPartyLicenceTarMatchesManifest(t *testing.T) {
	srcdir := os.Getenv("TEST_SRCDIR")
	workspace := os.Getenv("TEST_WORKSPACE")
	require.NotEmpty(t, srcdir, "TEST_SRCDIR must be set; run with bazel test")
	require.NotEmpty(t, workspace, "TEST_WORKSPACE must be set; run with bazel test")

	entries := map[string]string{}
	sourceFound := false
	for _, tarName := range []string{"third_party_licences_tar.tar", "engine_licences_tar.tar"} {
		path := filepath.Join(srcdir, workspace, "leaflab", "ui", tarName)
		f, err := os.Open(path)
		require.NoError(t, err)
		tr := tar.NewReader(f)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			data, err := io.ReadAll(tr)
			require.NoError(t, err)
			entries[hdr.Name] = string(data)
			if strings.HasSuffix(hdr.Name, "/SOURCE") {
				sourceFound = true
			}
		}
		require.NoError(t, f.Close())
	}
	require.True(t, sourceFound, "image tar has no SOURCE file")

	components := modelassets.Components()
	for _, component := range components {
		found := false
		for name, text := range entries {
			if strings.HasSuffix(name, "/"+component.ID+"/LICENSE.txt") {
				found = true
				assert.Equal(t, component.LicenceText, text, "tar licence text differs from manifest for %s", component.ID)
			}
		}
		assert.True(t, found, "image tar has no licence file for %s", component.ID)
	}
	assert.Len(t, entries, len(components)+1, "image tar must hold one licence file per component plus SOURCE")

	source := ""
	for name, text := range entries {
		if strings.HasSuffix(name, "/SOURCE") {
			source = text
		}
	}
	for _, want := range []string{"GPL-3.0-or-later", "NO WARRANTY", "CGAL", "openscad-2026.11-RC1.src.tar.gz", "225b86a01"} {
		assert.Contains(t, source, want, "image tar SOURCE missing %q", want)
	}
	for _, component := range components {
		for _, link := range component.SourceLinks {
			assert.Contains(t, source, link.URL, "image tar SOURCE missing link for %s", component.ID)
		}
	}
}
