// Package authtest helps tests of code built on libs/go/auth: it answers the
// consent page and provides in-memory stores.
package authtest

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var hiddenInput = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`)

// ConsentForm reads a consent page and returns its hidden fields.
func ConsentForm(page *http.Response) (url.Values, error) {
	body, err := io.ReadAll(page.Body)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	for _, m := range hiddenInput.FindAllStringSubmatch(string(body), -1) {
		form.Set(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
	}
	if form.Get("consent_token") == "" {
		return nil, fmt.Errorf("authtest: response (status %d) is not a consent page: %s", page.StatusCode, body)
	}
	return form, nil
}

// Decide answers the consent page with decision ("approve" or "deny"), sending
// the page's own cookies plus session, as a browser would. It closes page.Body.
func Decide(client *http.Client, page *http.Response, decision string, session ...*http.Cookie) (*http.Response, error) {
	defer page.Body.Close()
	form, err := ConsentForm(page)
	if err != nil {
		return nil, err
	}
	form.Set("decision", decision)

	target := *page.Request.URL
	target.RawQuery = ""
	req, err := http.NewRequest(http.MethodPost, target.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range append(page.Cookies(), session...) {
		req.AddCookie(c)
	}
	return client.Do(req)
}
