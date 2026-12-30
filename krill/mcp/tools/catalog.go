package tools

import (
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
)

// Catalog builds the MCP server for any /mcp filter from the same bundles the
// original mounts use. It is safe for concurrent use.
type Catalog struct {
	full     toolDeps
	readOnly toolDeps

	mu sync.Mutex
	// servers is bounded: mcpurl.Filter has at most 32 distinct values.
	servers map[mcpurl.Filter]*mcp.Server
}

// toolDeps is everything a tool can reach the database through.
type toolDeps struct {
	entities  *store.Store
	sessions  store.SessionStore
	assembler *work.Assembler
	querier   *slice.Querier
}

// newReadOnlyDeps returns dependencies through which the database refuses
// every write, all derived from entities so that none can be left writable.
func newReadOnlyDeps(entities *store.Store) toolDeps {
	ro := entities.ReadOnly(server.LogRefusedWrite)
	querier := slice.NewQuerier(ro)
	return toolDeps{
		entities:  ro,
		sessions:  ro.Sessions(),
		assembler: work.NewAssembler(ro.Tasks(), querier),
		querier:   querier,
	}
}

// NewCatalog returns a Catalog whose tools use the given dependencies, except
// that read-only servers use their own, derived from entities.
func NewCatalog(entities *store.Store, sessions store.SessionStore, assembler *work.Assembler, querier *slice.Querier) *Catalog {
	return &Catalog{
		full:     toolDeps{entities: entities, sessions: sessions, assembler: assembler, querier: querier},
		readOnly: newReadOnlyDeps(entities),
		servers:  map[mcpurl.Filter]*mcp.Server{},
	}
}

// Server returns the server offering exactly f's tools: the union of the
// personas f names, or every tool when it names none, plus the discovery and
// session tools that make the set usable. The same filter always returns the
// same server.
func (c *Catalog) Server(f mcpurl.Filter) *mcp.Server {
	c.mu.Lock()
	defer c.mu.Unlock()
	if srv, ok := c.servers[f]; ok {
		return srv
	}
	srv := c.build(f)
	c.servers[f] = srv
	return srv
}

func (c *Catalog) build(f mcpurl.Filter) *mcp.Server {
	srv := server.New()
	srv.AddReceivingMiddleware(server.WhagentPersonaMiddleware())
	reg, deps := server.NewRegistry(srv), c.full
	if f.ReadOnly() {
		reg, deps = server.NewReadOnlyRegistry(srv), c.readOnly
	}

	RegisterGetScope(reg, deps.entities.Scopes())
	RegisterListProducts(reg, deps.entities.Products())

	personas := f.Personas()
	if len(personas) == 0 {
		personas = []string{mcpurl.PersonaSpec, mcpurl.PersonaDesign, mcpurl.PersonaWork, mcpurl.PersonaOps}
	}
	// A tool in several bundles is registered again under the same name,
	// which replaces it: the server still lists it once.
	for _, persona := range personas {
		deps.registerPersona(reg, persona)
	}

	if reg.NeedsKrillSession() {
		RegisterInitSession(reg, deps.sessions, deps.entities.Scopes())
	}
	return srv
}

func (d toolDeps) registerPersona(reg *server.Registry, persona string) {
	switch persona {
	case mcpurl.PersonaSpec:
		RegisterAll(reg, d.querier)
	case mcpurl.PersonaDesign:
		RegisterDesignSurface(reg, d.entities, d.sessions, d.assembler, d.querier)
	case mcpurl.PersonaWork:
		RegisterWorkAll(reg, d.entities, d.sessions, d.assembler, d.querier)
	case mcpurl.PersonaOps:
		RegisterOpsSurface(reg, d.entities, d.sessions, d.assembler)
	}
}
