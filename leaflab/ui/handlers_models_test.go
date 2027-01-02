package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/models"
	"github.com/whale-net/everything/leaflab/ui/modelassets"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const (
	modelsPageTestSessionSecret = "models-page-route-test-secret-0123456789"
	modelsPageTestSessionName   = "leaflab-ui-models-page-route-test"
)

func newModelsPageTestMux(t *testing.T) *http.ServeMux {
	t.Helper()
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 issuer.URL,
			"authorization_endpoint": issuer.URL + "/authorize",
			"token_endpoint":         issuer.URL + "/token",
			"jwks_uri":               issuer.URL + "/jwks",
		})
	}))
	t.Cleanup(issuer.Close)

	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:             htmxauth.AuthModeOIDC,
		SessionSecret:    modelsPageTestSessionSecret,
		SessionName:      modelsPageTestSessionName,
		OIDCIssuer:       issuer.URL,
		OIDCClientID:     "ui",
		OIDCClientSecret: "secret",
		OIDCRedirectURL:  "http://ui.test/auth/callback",
	})
	require.NoError(t, err)
	app := &App{config: &Config{AuthMode: "oidc"}, auth: authn}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return mux
}

// modelsPageTestCookie forges a session cookie for one signed-in user using
// the same secret/name the test authenticator's cookie store reads.
func modelsPageTestCookie(t *testing.T, username string) *http.Cookie {
	t.Helper()
	sm := htmxauth.NewSessionManager(modelsPageTestSessionSecret, modelsPageTestSessionName)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	sess, err := sm.GetSession(req)
	require.NoError(t, err)
	sess.Values["authenticated"] = true
	sess.Values["sub"] = "sub-" + username
	sess.Values["preferred_username"] = username
	sess.Values["name"] = username
	sess.Values["access_token"] = "token-" + username
	require.NoError(t, sess.Save(req, rec))
	cookies := rec.Result().Cookies()
	require.NotEmpty(t, cookies)
	return cookies[0]
}

func modelsPageTestGet(mux *http.ServeMux, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func modelsPageTestCards(t *testing.T, body string) map[string]string {
	t.Helper()
	re := regexp.MustCompile(`(?s)<article[^>]*data-model-id="([^"]+)"[^>]*>(.*?)</article>`)
	cards := make(map[string]string)
	for _, match := range re.FindAllStringSubmatch(body, -1) {
		cards[match[1]] = match[2]
	}
	return cards
}

func modelsPageTestAssertFields(t *testing.T, where, fragment string, m models.Model) {
	t.Helper()
	for _, want := range []string{
		m.Name,
		m.Description,
		m.Quantity,
		m.Orientation,
		m.Supports,
		m.Material,
	} {
		if want == "" {
			continue
		}
		assert.Contains(t, fragment, want, "%s: %s missing field %q", where, m.ID, want)
	}
	if m.QuantityNote != "" {
		assert.Contains(t, fragment, m.QuantityNote, "%s: %s missing quantity note", where, m.ID)
	}
	if m.Alternative {
		assert.Contains(t, fragment, "Alternative", "%s: %s missing alternative marker", where, m.ID)
	}
	if m.Reference {
		assert.Contains(t, fragment, "Fit and reference model, not a part to print", "%s: %s missing reference marker", where, m.ID)
	}
	hardware := m.Hardware
	if len(hardware) == 0 {
		hardware = []string{"None"}
	}
	for _, item := range hardware {
		assert.Contains(t, fragment, item, "%s: %s missing hardware %q", where, m.ID, item)
	}
}

func modelsPageTestAssertNoExternalOrInline(t *testing.T, where, body string) {
	t.Helper()
	for _, forbidden := range []string{"http://", "https://", "javascript:"} {
		assert.NotContains(t, body, forbidden, "%s: contains external URL %q", where, forbidden)
	}
	inline := []*regexp.Regexp{
		regexp.MustCompile(`(?i)<style\b`),
		regexp.MustCompile(`(?i)\sstyle\s*=`),
		regexp.MustCompile(`(?i)\son[a-z]+\s*=`),
	}
	for _, re := range inline {
		assert.Empty(t, re.FindString(body), "%s: contains inline markup %s", where, re)
	}
	for _, tag := range regexp.MustCompile(`<script\b[^>]*>`).FindAllString(body, -1) {
		assert.Regexp(t, `src="/models/assets/`+regexp.QuoteMeta(modelassets.Version())+`/`, tag, "%s: script tag is not self-hosted/versioned", where)
	}
	// No inline script: every <script ...> body must be empty.
	scriptRe := regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script>`)
	for _, match := range scriptRe.FindAllStringSubmatch(body, -1) {
		assert.Empty(t, strings.TrimSpace(match[1]), "%s: script tag has inline content", where)
	}
}

func TestModelsRoute_ListShowsEveryCatalogueModelAndField(t *testing.T) {
	mux := newModelsPageTestMux(t)
	cookie := modelsPageTestCookie(t, "alice")

	rec := modelsPageTestGet(mux, "/models", cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	total := 0
	for _, enclosure := range models.Enclosures() {
		assert.Contains(t, body, enclosure.Name)
		assert.Contains(t, body, enclosure.Holds)
		for _, family := range enclosure.Families() {
			assert.Contains(t, body, `data-family="`+family.Name+`"`)
		}
		total += len(enclosure.Models)
	}
	assert.Contains(t, body, `<script type="module" src="`+modelassets.URL("model_gallery.js")+`"></script>`, "list must load the gallery module")
	require.Equal(t, 18, total, "catalogue unexpectedly changed size")

	cards := modelsPageTestCards(t, body)
	require.Len(t, cards, total, "list must render every catalogue model exactly once")
	for id := range cards {
		_, ok := models.ByID(id)
		assert.True(t, ok, "list rendered a model not in the catalogue: %q", id)
	}
	for _, enclosure := range models.Enclosures() {
		for _, m := range enclosure.Models {
			card, ok := cards[m.ID]
			if !assert.True(t, ok, "list missing model %s", m.ID) {
				continue
			}
			modelsPageTestAssertFields(t, "list", card, m)
			assert.Contains(t, card, `href="/models/`+m.ID+`"`)
			assert.NotContains(t, card, "Download STL", "list should not carry the detail download action")
		}
	}

	// Specific catalogue wording the requirements call out.
	portBlank, ok := cards["port_blank"]
	require.True(t, ok)
	assert.Contains(t, portBlank, "1 per unused port (0–4)")
	assert.Contains(t, portBlank, "Print one blank for each unused cable port.")
	perfboard, ok := cards["perfboard"]
	require.True(t, ok)
	assert.Contains(t, perfboard, "Fit and reference model, not a part to print")
	assert.Contains(t, perfboard, "Fit and reference model of a bought 2 × 8 cm strip perfboard, not a part to print.")
	hubBody, ok := cards["hub_body"]
	require.True(t, ok)
	assert.Contains(t, hubBody, "Alternative to hub_body_terminal — print one of the two.")
	assert.Contains(t, hubBody, "Alternative")
	hubTerminal, ok := cards["hub_body_terminal"]
	require.True(t, ok)
	assert.Contains(t, hubTerminal, "Alternative to hub_body — print one of the two.")
	assert.Contains(t, hubTerminal, "Alternative")

	assert.NotContains(t, body, `id="model-viewer"`, "list must not mount the 3D viewer")
}

func TestModelsRoute_DetailPageDownloadResolvesThroughAssetHandler(t *testing.T) {
	mux := newModelsPageTestMux(t)
	cookie := modelsPageTestCookie(t, "alice")

	anchorRe := regexp.MustCompile(`<a[^>]*>[^<]*Download STL</a>`)

	for _, enclosure := range models.Enclosures() {
		for _, m := range enclosure.Models {
			rec := modelsPageTestGet(mux, "/models/"+m.ID, cookie)
			require.Equal(t, http.StatusOK, rec.Code, m.ID)
			body := rec.Body.String()

			modelsPageTestAssertFields(t, "detail", body, m)
			assert.Contains(t, body, enclosure.Name)
			assert.Contains(t, body, enclosure.Holds)
			assert.Contains(t, body, `href="/models"`, "detail must link back to the list")

			for _, sibling := range enclosure.Models {
				if sibling.ID == m.ID {
					continue
				}
				assert.Contains(t, body, `href="/models/`+sibling.ID+`"`, "%s missing sibling link %s", m.ID, sibling.ID)
			}

			anchors := anchorRe.FindAllString(body, -1)
			require.Len(t, anchors, 1, "%s must have exactly one Download STL action", m.ID)
			download := anchors[0]
			wantHref := modelassets.URL(m.ID + ".stl")
			wantName := models.STLFileName(m.ID)
			assert.Contains(t, download, `href="`+wantHref+`"`)
			assert.Contains(t, download, `download="`+wantName+`"`)

			assetRec := modelsPageTestGet(mux, wantHref, cookie)
			require.Equal(t, http.StatusOK, assetRec.Code, m.ID)
			assert.Equal(t, "model/stl", assetRec.Header().Get("Content-Type"), m.ID)
			assert.Contains(t, assetRec.Header().Get("Content-Disposition"), `leaflab-`+m.ID+`.stl`, m.ID)
			wantBytes, ok := models.STL(m.ID)
			require.True(t, ok, m.ID)
			assert.Equal(t, wantBytes, assetRec.Body.Bytes(), m.ID)
		}
	}
}

func TestModelsRoute_UnauthenticatedRefused(t *testing.T) {
	mux := newModelsPageTestMux(t)
	for _, path := range []string{"/models", "/models/mux_box"} {
		rec := modelsPageTestGet(mux, path, nil)
		assert.Equal(t, http.StatusSeeOther, rec.Code, path)
		assert.True(t, strings.HasPrefix(rec.Header().Get("Location"), "/auth/login"), path)
		assert.NotContains(t, rec.Body.String(), "Mux box body", path)
		assert.NotContains(t, rec.Body.String(), "3D models", path)
	}
}

func TestModelsRoute_TwoUsersGetSameContent(t *testing.T) {
	mux := newModelsPageTestMux(t)
	alice := modelsPageTestCookie(t, "alice")
	bob := modelsPageTestCookie(t, "bob")

	for _, path := range []string{"/models", "/models/mux_box"} {
		aliceRec := modelsPageTestGet(mux, path, alice)
		bobRec := modelsPageTestGet(mux, path, bob)
		require.Equal(t, http.StatusOK, aliceRec.Code, path)
		require.Equal(t, http.StatusOK, bobRec.Code, path)

		aliceBody := aliceRec.Body.String()
		bobBody := bobRec.Body.String()
		require.Contains(t, aliceBody, ">alice<", path)
		require.Contains(t, bobBody, ">bob<", path)
		assert.Equal(t,
			strings.ReplaceAll(aliceBody, "alice", "USER"),
			strings.ReplaceAll(bobBody, "bob", "USER"),
			"%s: content differs between signed-in users", path)
	}
}

func TestModelsRoute_UnknownIDIsReal404(t *testing.T) {
	mux := newModelsPageTestMux(t)
	cookie := modelsPageTestCookie(t, "alice")

	rec := modelsPageTestGet(mux, "/models/no_such_model", cookie)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "Model not found")
	assert.Contains(t, rec.Body.String(), `href="/models"`)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
}

func TestModelsRoute_SecurityHeadersAndNoExternalOrInlineAssets(t *testing.T) {
	mux := newModelsPageTestMux(t)
	cookie := modelsPageTestCookie(t, "alice")

	for _, tc := range []struct {
		path string
		csp  string
	}{
		{"/models", modelsCSP},
		{"/models/mux_box", modelDetailCSP},
		{"/models/no_such_model", modelDetailCSP},
	} {
		rec := modelsPageTestGet(mux, tc.path, cookie)
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"), tc.path)
		assert.Equal(t, tc.csp, rec.Header().Get("Content-Security-Policy"), tc.path)
		assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"), tc.path)
		modelsPageTestAssertNoExternalOrInline(t, tc.path, rec.Body.String())
	}
}

func TestModelDetail_DoesNotRequestEngine(t *testing.T) {
	mux := newModelsPageTestMux(t)
	cookie := modelsPageTestCookie(t, "alice")

	rec := modelsPageTestGet(mux, "/models/mux_box", cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, name := range []string{"openscad.js", "openscad.wasm", "openscad_worker.js"} {
		assert.NotContains(t, body, name, "detail page references engine file %q", name)
	}
	for _, marker := range []string{"WebAssembly", "openscad-engine"} {
		assert.NotContains(t, body, marker, "detail page wires up the engine (%q)", marker)
	}
}
