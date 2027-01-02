// Package keycloak provides calling's read-only tester number source.
package keycloak

import (
	"context"
	"errors"
	"net/http"
)

const DefaultNumberAttribute = "calling_phone_number"

// Config identifies the tester realm and calling's read-only service account.
type Config struct {
	Issuer          string
	ClientID        string
	ClientSecret    string
	NumberAttribute string
}

// NumberSource supplies a number to the dial step without keeping a copy.
type NumberSource struct {
	cfg    Config
	client *http.Client
}

func New(cfg Config, client *http.Client) *NumberSource {
	return &NumberSource{cfg: cfg, client: client}
}

var errNumberRead = errors.New("number could not be read")

// TesterNumber fails closed until the Keycloak lookup is implemented.
func (*NumberSource) TesterNumber(context.Context, string) (string, error) {
	return "", errNumberRead
}
