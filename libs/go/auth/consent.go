package auth

import (
	"bytes"
	"crypto/subtle"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/whale-net/everything/libs/go/htmxbase"
)

// Form fields the consent page posts back alongside the authorize parameters.
const (
	consentTokenField    = "consent_token"
	consentDecisionField = "decision"

	consentApprove = "approve"
	consentDeny    = "deny"
)

// maxConsentFormBytes bounds the POST /authorize body.
const maxConsentFormBytes = 64 << 10

// maxClientNameRunes bounds the self-asserted client name shown to the user.
const maxClientNameRunes = 60

// authorizeParams are the request parameters the consent form carries from
// GET /authorize to POST /authorize.
var authorizeParams = []string{
	"response_type", "client_id", "redirect_uri",
	"code_challenge", "code_challenge_method",
	"state", "scope", "resource",
}

// pickAuthorizeParams copies only authorizeParams out of v.
func pickAuthorizeParams(v url.Values) url.Values {
	out := url.Values{}
	for _, name := range authorizeParams {
		if value := v.Get(name); value != "" {
			out.Set(name, value)
		}
	}
	return out
}

// consentCookieName uses the __Host- prefix on https so a sibling subdomain
// cannot plant the cookie. The prefix requires Secure, which plain-http
// loopback development cannot satisfy.
func (p *Provider) consentCookieName() string {
	if p.consentCookieSecure() {
		return "__Host-mcp_consent"
	}
	return "mcp_consent"
}

func (p *Provider) consentCookieSecure() bool {
	return strings.HasPrefix(strings.ToLower(p.cfg.Issuer), "https://")
}

var consentTokenPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// consentToken returns the browser's consent token, setting the cookie if it
// has none. An existing token is reused so parallel sign-ins in several tabs
// all stay valid.
func (p *Provider) consentToken(w http.ResponseWriter, r *http.Request) (string, error) {
	if c, err := r.Cookie(p.consentCookieName()); err == nil && consentTokenPattern.MatchString(c.Value) {
		return c.Value, nil
	}
	token, err := generateToken()
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     p.consentCookieName(),
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   p.consentCookieSecure(),
		SameSite: http.SameSiteLaxMode,
	})
	return token, nil
}

// consentDecision returns the user's decision, or "" when the request did not
// come from a consent page this browser was shown. The form token must match
// the cookie, which another site can neither read nor set.
func (p *Provider) consentDecision(r *http.Request) string {
	if r.Method != http.MethodPost {
		return ""
	}
	c, err := r.Cookie(p.consentCookieName())
	if err != nil || !consentTokenPattern.MatchString(c.Value) {
		return ""
	}
	if subtle.ConstantTimeCompare([]byte(c.Value), []byte(r.PostForm.Get(consentTokenField))) != 1 {
		return ""
	}
	switch d := r.PostForm.Get(consentDecisionField); d {
	case consentApprove, consentDeny:
		return d
	}
	return ""
}

type consentField struct{ Name, Value string }

type consentPageData struct {
	StylesheetURL string
	ClientName    string
	ResourceName  string
	ResourceURL   string
	Persona       string
	Destination   string
	ThisComputer  bool
	Fields        []consentField
}

// renderConsent shows who is asking, where access will be sent, and what is
// granted at resourceURL. It never redirects and never issues a code.
func (p *Provider) renderConsent(w http.ResponseWriter, r *http.Request, client OAuthClient, params url.Values, persona, resourceURL string) {
	token, err := p.consentToken(w, r)
	if err != nil {
		http.Error(w, "auth: could not prepare the confirmation page", http.StatusInternalServerError)
		return
	}
	dest, local := describeRedirect(params.Get("redirect_uri"))
	resourceName := p.cfg.ResourceName
	if resourceName == "" {
		resourceName = "this service"
	}
	data := consentPageData{
		StylesheetURL: htmxbase.DaisyUICSSURL,
		ClientName:    displayClientName(client.Metadata.ClientName),
		ResourceName:  resourceName,
		ResourceURL:   resourceURL,
		Persona:       strings.ReplaceAll(persona, "_", " "),
		Destination:   dest,
		ThisComputer:  local,
		Fields:        []consentField{{consentTokenField, token}},
	}
	for _, name := range authorizeParams {
		if params.Has(name) {
			data.Fields = append(data.Fields, consentField{name, params.Get(name)})
		}
	}

	var buf bytes.Buffer
	if err := consentTemplate.Execute(&buf, data); err != nil {
		http.Error(w, "auth: could not render the confirmation page", http.StatusInternalServerError)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	// No scripts, and no framing: the click on Allow must be the user's own.
	// form-action is left out because browsers apply it to the redirect that
	// follows the post, which goes to the client.
	h.Set("Content-Security-Policy",
		"default-src 'none'; style-src https://cdn.jsdelivr.net 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusForbidden)
	}
	_, _ = w.Write(buf.Bytes())
}

// describeRedirect names where the code will be sent: the host for web
// clients, the scheme for native apps, and whether it stays on this computer.
func describeRedirect(redirectURI string) (dest string, local bool) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		return asciiOnly(redirectURI), false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return asciiOnly(u.Host), isLoopbackHost(u.Hostname())
	default:
		return asciiOnly(u.Scheme) + "://", false
	}
}

// asciiOnly escapes non-ASCII so a lookalike host cannot pass for a real one.
func asciiOnly(s string) string {
	return strings.Trim(strconv.QuoteToASCII(s), `"`)
}

// displayClientName makes a self-asserted client name safe to show: control
// and text-direction characters are dropped and the length is capped.
func displayClientName(name string) string {
	name = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > maxClientNameRunes {
		name = string(runes[:maxClientNameRunes]) + "…"
	}
	return name
}

// consentTemplate is a standalone page with daisyUI classes only. Inline style
// attributes cover layout, because Tailwind utilities need a script the page's
// CSP forbids.
var consentTemplate = template.Must(template.New("consent").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Allow access to {{.ResourceName}}?</title>
<link rel="stylesheet" href="{{.StylesheetURL}}">
</head>
<body style="margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,sans-serif;background:var(--color-base-200)">
<main class="card card-border" style="box-sizing:border-box;width:min(32rem,calc(100% - 2rem));margin:1rem 0;background:var(--color-base-100)">
<div class="card-body">
<h1 class="card-title" style="margin:0">Allow access to {{.ResourceName}}?</h1>
<p style="margin:0">{{if .ClientName}}An app calling itself <strong style="overflow-wrap:anywhere">{{.ClientName}}</strong>{{else}}An unnamed app{{end}} wants to use {{.ResourceName}} as you.</p>
<dl style="margin:0;display:grid;gap:.75rem">
<div><dt>Access will be sent to</dt><dd style="margin:0;overflow-wrap:anywhere"><strong>{{.Destination}}</strong>{{if .ThisComputer}} <span class="badge badge-soft">This computer</span>{{end}}</dd></div>
<div><dt>Service</dt><dd style="margin:0;overflow-wrap:anywhere">{{.ResourceURL}}</dd></div>
{{if .Persona}}<div><dt>Your role</dt><dd style="margin:0"><span class="badge badge-soft">{{.Persona}}</span></dd></div>{{end}}
</dl>
<div class="alert {{if .ThisComputer}}alert-info{{else}}alert-warning{{end}}" role="note">
{{if .ThisComputer}}<span>Allow this only if you just started signing in from an app on this computer.</span>
{{else}}<span>This sends access to another site or app. Allow it only if you started this sign-in and recognize the address above.</span>{{end}}
</div>
<form method="post" action="authorize" class="card-actions" style="justify-content:flex-end">
{{range .Fields}}<input type="hidden" name="{{.Name}}" value="{{.Value}}">
{{end}}<button class="btn {{if .ThisComputer}}btn-ghost{{else}}btn-primary{{end}}" type="submit" name="decision" value="deny">Don't allow</button>
<button class="btn {{if .ThisComputer}}btn-primary{{else}}btn-outline{{end}}" type="submit" name="decision" value="approve">Allow access</button>
</form>
</div>
</main>
</body>
</html>
`))
