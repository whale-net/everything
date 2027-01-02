// Package ui is calling's operator page: one signed-in page for the tester
// list, starting a test call, stopping all calling, and reading the call list.
package ui

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/callend"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// DefaultOperatorRole is the realm role every page and action requires when
// Config.OperatorRole is unset.
const DefaultOperatorRole = "calling-operator"

// WordingVersions are the tester wording versions an entry can record. A
// change to the wording in calling/README.md adds one.
var WordingVersions = []string{"v1"}

// Config is the operator page's configuration.
type Config struct {
	// OperatorRole is the realm role every page and action requires.
	OperatorRole string
	// Issuer is the Keycloak realm issuer stamped on every store.Identity the
	// page writes. Empty refuses every write that needs an identity.
	Issuer string
}

// Authenticator is the part of libs/go/htmxauth the page uses. It is an
// interface so tests can sign in a person who is not the operator.
type Authenticator interface {
	RequireAuth(next http.Handler) http.Handler
	HandleLogin(w http.ResponseWriter, r *http.Request)
	HandleCallback(w http.ResponseWriter, r *http.Request)
	HandleLogout(w http.ResponseWriter, r *http.Request)
	CurrentUser(r *http.Request) (*htmxauth.UserInfo, error)
}

// Store is the part of calling/store the operator page reads and writes.
type Store interface {
	AddTesterEntry(ctx context.Context, e store.TesterEntry) (store.TesterEntry, error)
	ListTesterEntries(ctx context.Context) ([]store.TesterEntry, error)
	TesterEntryByID(ctx context.Context, id uuid.UUID) (store.TesterEntry, error)
	ListTestCalls(ctx context.Context) ([]store.TestCall, error)
	StopSwitch(ctx context.Context) (store.StopSwitchState, error)
	SetStopSwitch(ctx context.Context, stopped bool, by store.Identity) error
}

// Dialer places a test call; implemented by calling/dial.Service.
type Dialer interface {
	StartTestCall(ctx context.Context, in dial.StartTestCallInput) (store.TestCall, error)
}

// CallEnder stops all calling and ends a tester's entry; implemented by
// calling/callend.Service.
type CallEnder interface {
	StopAll(ctx context.Context, by store.Identity) (callend.StopAllResult, error)
	EndTester(ctx context.Context, tester store.Identity) error
}

// Deps are the page's collaborators.
type Deps struct {
	Auth   Authenticator
	Store  Store
	Dialer Dialer
	Ender  CallEnder
	Now    func() time.Time
}

// App serves the operator page.
type App struct {
	cfg    Config
	auth   Authenticator
	store  Store
	dialer Dialer
	ender  CallEnder
	now    func() time.Time
}

// New returns the operator page app. An empty OperatorRole uses
// DefaultOperatorRole, and a nil Now uses time.Now.
func New(cfg Config, deps Deps) *App {
	if cfg.OperatorRole == "" {
		cfg.OperatorRole = DefaultOperatorRole
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &App{
		cfg:    cfg,
		auth:   deps.Auth,
		store:  deps.Store,
		dialer: deps.Dialer,
		ender:  deps.Ender,
		now:    deps.Now,
	}
}
