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
	entities  *store.Store
	sessions  store.SessionStore
	assembler *work.Assembler
	querier   *slice.Querier

	mu sync.Mutex
	// servers is bounded: mcpurl.Filter has at most 32 distinct values.
	servers map[mcpurl.Filter]*mcp.Server
}

// NewCatalog returns a Catalog whose tools use the given dependencies.
func NewCatalog(entities *store.Store, sessions store.SessionStore, assembler *work.Assembler, querier *slice.Querier) *Catalog {
	return &Catalog{
		entities:  entities,
		sessions:  sessions,
		assembler: assembler,
		querier:   querier,
		servers:   map[mcpurl.Filter]*mcp.Server{},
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
	reg := server.NewRegistry(srv)
	if f.ReadOnly() {
		reg = server.NewReadOnlyRegistry(srv)
	}

	RegisterGetScope(reg, c.entities.Scopes())
	RegisterListProducts(reg, c.entities.Products())

	personas := f.Personas()
	if len(personas) == 0 {
		personas = []string{mcpurl.PersonaSpec, mcpurl.PersonaDesign, mcpurl.PersonaWork, mcpurl.PersonaOps}
	}
	// A tool in several bundles is registered again under the same name,
	// which replaces it: the server still lists it once.
	for _, persona := range personas {
		c.registerPersona(reg, persona)
	}

	if reg.NeedsKrillSession() {
		RegisterInitSession(reg, c.sessions, c.entities.Scopes())
	}
	return srv
}

func (c *Catalog) registerPersona(reg *server.Registry, persona string) {
	switch persona {
	case mcpurl.PersonaSpec:
		RegisterAll(reg, c.querier)
	case mcpurl.PersonaDesign:
		RegisterDesignSurface(reg, c.entities, c.sessions, c.assembler, c.querier)
	case mcpurl.PersonaWork:
		RegisterWorkAll(reg, c.entities, c.sessions, c.assembler, c.querier)
	case mcpurl.PersonaOps:
		RegisterOpsSurface(reg, c.entities, c.sessions, c.assembler)
	}
}
