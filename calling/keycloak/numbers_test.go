package keycloak

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const (
	numberTestRealm = "/auth/realms/testers"
	numberTestToken = numberTestRealm + "/protocol/openid-connect/token"
	numberTestUser  = "/auth/admin/realms/testers/users/tester%20id"
)

func TestNumberSourceReadsOneUserFresh(t *testing.T) {
	numbers := []string{"+12025550147", "+12025550148"}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(requests.Add(1) - 1)
		if n >= 2*len(numbers) {
			t.Error("unexpected additional Keycloak request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		token := fmt.Sprintf("read-token-%d", n/2)
		if n%2 == 0 {
			id, secret, ok := r.BasicAuth()
			if r.Method != http.MethodPost || r.URL.RequestURI() != numberTestToken ||
				!ok || id != "calling-dev" || secret != "test-secret" || r.PostFormValue("grant_type") != "client_credentials" {
				t.Error("expected client credentials grant at the issuer's token endpoint")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = fmt.Fprintf(w, `{"access_token":%q}`, token)
			return
		}
		if r.Method != http.MethodGet || r.URL.RequestURI() != numberTestUser || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("expected one GET by escaped user ID with the current token")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, `{"attributes":{"calling_phone_number":[%q],"other":["+12025550149"]}}`, numbers[n/2])
	}))
	defer srv.Close()

	source := New(Config{Issuer: srv.URL + numberTestRealm, ClientID: "calling-dev", ClientSecret: "test-secret"}, srv.Client())
	for i, want := range numbers {
		if got, err := source.TesterNumber(t.Context(), "tester id"); err != nil || got != want {
			t.Fatalf("lookup %d did not return the current number from the default attribute: %v", i+1, err)
		}
		if got := requests.Load(); got != int32(2*(i+1)) {
			t.Fatalf("lookup %d finished after %d requests; want one grant and one read per lookup", i+1, got)
		}
	}
}

func TestNumberSourceDoesNotFollowRedirectsOrExposeErrors(t *testing.T) {
	const failure = `{"error":"lookup failed for +12025550147"}`
	for _, tc := range []struct {
		name, endpoint, reply string
		status                int
		wantError             bool
	}{
		{"token denied", numberTestToken, failure, http.StatusUnauthorized, true},
		{"token redirect", numberTestToken, "", http.StatusTemporaryRedirect, true},
		{"read denied", numberTestUser, failure, http.StatusForbidden, true},
		{"read redirect", numberTestUser, "", http.StatusTemporaryRedirect, true},
		{"bad response", numberTestUser, `invalid JSON: +12025550147`, http.StatusOK, true},
		{"missing configured attribute", numberTestUser, `{"attributes":{"calling_phone_number":["+12025550147"]}}`, http.StatusOK, false},
		{"non-array attribute", numberTestUser, `{"attributes":{"test_attribute":"+12025550147"}}`, http.StatusOK, false},
		{"ambiguous attribute", numberTestUser, `{"attributes":{"test_attribute":["+12025550147","+12025550148"]}}`, http.StatusOK, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.RequestURI() {
				case tc.endpoint:
					w.Header().Set("Location", "/unexpected")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.reply)
				case numberTestToken:
					_, _ = io.WriteString(w, `{"access_token":"read-token"}`)
				default:
					t.Error("unexpected Keycloak request after refusal or redirect")
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			source := New(Config{
				Issuer: srv.URL + numberTestRealm, ClientID: "calling-dev", ClientSecret: "test-secret", NumberAttribute: "test_attribute",
			}, srv.Client())

			got, err := source.TesterNumber(t.Context(), "tester id")
			if got != "" {
				t.Error("failed read or unusable attribute returned a number")
			}
			if tc.wantError {
				if err == nil || err.Error() != "number could not be read" {
					t.Error("failed read did not return the fixed error")
				}
			} else if err != nil {
				t.Error("unusable attribute should not be a read error")
			}
		})
	}
}
