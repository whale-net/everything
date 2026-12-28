//go:build integration

package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/store"
)

// guardRefusal is how Postgres words a write refused in a read-only
// transaction.
const guardRefusal = "in a read-only transaction"

var guardQueries = []string{readonlyQuery, "?mode=readonly&personas=work", "?mode=readonly&personas=ops,spec"}

// ── the server's log ────────────────────────────────────────────────────────

// guardLog collects what is logged, as JSON lines.
type guardLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *guardLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// captureGuardLog installs a default logger the way logging.Configure does.
func captureGuardLog(t *testing.T) *guardLog {
	t.Helper()
	l := &guardLog{}
	old, flags := slog.Default(), log.Flags()
	slog.SetDefault(slog.New(slog.NewJSONHandler(l, nil)))
	t.Cleanup(func() {
		slog.SetDefault(old)
		log.SetOutput(os.Stderr)
		log.SetFlags(flags)
	})
	return l
}

// takeErrors returns the tool named by each refused write logged at ERROR
// since the last call.
func (l *guardLog) takeErrors(t *testing.T) []string {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	tools := []string{}
	for line := range strings.Lines(l.buf.String()) {
		var entry struct{ Level, Msg, Tool, Error string }
		require.NoError(t, json.Unmarshal([]byte(line), &entry), line)
		if entry.Level == "ERROR" && strings.Contains(entry.Error, guardRefusal) {
			tools = append(tools, entry.Tool)
		}
	}
	l.buf.Reset()
	return tools
}

// ── tools that write but are registered as reads ────────────────────────────

type guardProbeInput struct {
	Write bool `json:"write"`
}

type guardProbeOutput struct {
	Done bool `json:"done"`
}

// addGuardProbe offers a tool at query, registered as one that changes
// nothing, whose handler runs f with the store that URL's tools use.
func (w *endpointWorld) addGuardProbe(t *testing.T, query, name string, f func(context.Context, *store.Store, bool) error) {
	t.Helper()
	filter, err := mcpurl.ParseFilter(strings.TrimPrefix(query, "?"))
	require.NoError(t, err)
	reg, entities := server.NewRegistry(w.catalog.Server(filter)), w.entities
	if filter.ReadOnly() {
		reg, entities = server.NewReadOnlyRegistry(w.catalog.Server(filter)), w.entities.ReadOnly(server.LogRefusedWrite)
	}
	server.RegisterRead(reg, &mcp.Tool{Name: name},
		func(ctx context.Context, _ *mcp.CallToolRequest, in guardProbeInput) (*mcp.CallToolResult, guardProbeOutput, error) {
			return nil, guardProbeOutput{Done: true}, f(ctx, entities, in.Write)
		})
}

// writeInTransaction writes in a transaction the store opens explicitly.
func (w *endpointWorld) writeInTransaction(ctx context.Context, entities *store.Store) error {
	_, err := entities.Products().Create(ctx, w.world.Product.ScopeID, "probe "+uuid.NewString(), "written")
	return err
}

// writeOneStatement writes with a single statement and no transaction.
func (w *endpointWorld) writeOneStatement(ctx context.Context, entities *store.Store) error {
	subject := store.Subject{Iss: "iss", Sub: "sub", Kind: store.SubjectKindHuman}
	_, err := entities.Sessions().InitSession(ctx, w.world.Product.ScopeID, subject, subject, nil)
	return err
}

func TestReadonlyGuard_RefusesAToolThatWrites(t *testing.T) {
	w := newEndpointWorld(t)
	logged := captureGuardLog(t)
	for name, write := range map[string]func(context.Context, *store.Store) error{
		"probe_transaction": w.writeInTransaction,
		"probe_statement":   w.writeOneStatement,
	} {
		probe := func(ctx context.Context, entities *store.Store, doWrite bool) error {
			if !doWrite {
				_, err := entities.Products().GetCurrentByID(ctx, w.world.Product.ID)
				return err
			}
			return write(ctx, entities)
		}
		for _, query := range guardQueries {
			t.Run(name+query, func(t *testing.T) {
				w.addGuardProbe(t, query, name, probe)
				token, cred := w.mintBound(t, "swarm_operator", w.url(query))
				before := w.readonlySnap(t, cred.ID)

				_, failure := w.readonlyCall(t, query, token, name, map[string]any{"write": false})
				assert.Empty(t, failure, "the tool works while it only reads")
				assert.Empty(t, logged.takeErrors(t))

				_, failure = w.readonlyCall(t, query, token, name, map[string]any{"write": true})
				assert.Contains(t, failure, guardRefusal)
				assert.Equal(t, []string{name}, logged.takeErrors(t))
				assert.Empty(t, readonlyDiff(before, w.readonlySnap(t, cred.ID)))
			})
		}
		t.Run(name+" unfiltered", func(t *testing.T) {
			w.addGuardProbe(t, "", name, probe)
			token, cred := w.mintBound(t, "swarm_operator", w.url(""))
			before := w.readonlySnap(t, cred.ID)
			_, failure := w.readonlyCall(t, "", token, name, map[string]any{"write": true})
			assert.Empty(t, failure)
			assert.Empty(t, logged.takeErrors(t))
			assert.NotEmpty(t, readonlyDiff(before, w.readonlySnap(t, cred.ID)))
		})
	}
}

func TestReadonlyGuard_RefusesAWriteStartedAfterTheToolReturns(t *testing.T) {
	w := newEndpointWorld(t)
	logged := captureGuardLog(t)
	for name, tc := range map[string]struct {
		detach   func(context.Context) context.Context
		wantTool string
	}{
		"probe_late":          {context.WithoutCancel, "probe_late"},
		"probe_late_detached": {func(context.Context) context.Context { return context.Background() }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			returned, wrote := make(chan struct{}), make(chan error, 1)
			w.addGuardProbe(t, readonlyQuery, name, func(ctx context.Context, entities *store.Store, _ bool) error {
				go func() {
					<-returned
					wrote <- w.writeInTransaction(tc.detach(ctx), entities)
				}()
				return nil
			})
			token, cred := w.mintBound(t, "swarm_operator", w.url(readonlyQuery))
			before := w.readonlySnap(t, cred.ID)
			_, failure := w.readonlyCall(t, readonlyQuery, token, name, map[string]any{"write": true})
			require.Empty(t, failure, "the tool has already answered")
			close(returned)
			select {
			case err := <-wrote:
				assert.ErrorContains(t, err, guardRefusal)
			case <-time.After(30 * time.Second):
				t.Fatal("the late write never finished")
			}
			assert.Equal(t, []string{tc.wantTool}, logged.takeErrors(t))
			assert.Empty(t, readonlyDiff(before, w.readonlySnap(t, cred.ID)))
		})
	}
}

// With one connection in the pool, every call reuses it until it is
// terminated, and then its replacement.
func TestReadonlyGuard_HoldsOnReusedAndReplacedConnections(t *testing.T) {
	w := newEndpointWorld(t, func(cfg *pgxpool.Config) { cfg.MaxConns = 1 })
	admin, err := pgx.ConnectConfig(t.Context(), w.pool.Config().ConnConfig)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	backend := func(ctx context.Context) (pid int) {
		// The first use of a terminated connection fails and discards it.
		for range 3 {
			if err = w.pool.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err == nil {
				return pid
			}
		}
		assert.NoError(t, err)
		return 0
	}

	probe := func(ctx context.Context, entities *store.Store, _ bool) error {
		return w.writeInTransaction(ctx, entities)
	}
	w.addGuardProbe(t, readonlyQuery, "probe_write", probe)
	w.addGuardProbe(t, "", "probe_write", probe)
	narrow, cred := w.mintBound(t, "swarm_operator", w.url(readonlyQuery))
	wide, wideCred := w.mintBound(t, "swarm_operator", w.url(""))
	refused := func() {
		t.Helper()
		before := w.readonlySnap(t, cred.ID)
		_, failure := w.readonlyCall(t, readonlyQuery, narrow, "probe_write", map[string]any{"write": true})
		assert.Contains(t, failure, guardRefusal)
		assert.Empty(t, readonlyDiff(before, w.readonlySnap(t, cred.ID)))
	}
	writes := func() {
		t.Helper()
		before := w.readonlySnap(t, wideCred.ID)
		_, failure := w.readonlyCall(t, "", wide, "probe_write", map[string]any{"write": true})
		assert.Empty(t, failure)
		assert.NotEmpty(t, readonlyDiff(before, w.readonlySnap(t, wideCred.ID)))
	}

	first := backend(t.Context())
	for range 3 {
		refused()
		writes()
	}
	require.Equal(t, first, backend(t.Context()), "all of those calls shared one connection")

	_, err = admin.Exec(t.Context(), `SELECT pg_terminate_backend($1, 10000)`, first)
	require.NoError(t, err)
	second := backend(t.Context())
	require.NotEqual(t, first, second)
	refused()
	writes()
	refused()

	// The connection is lost while a tool is running, and the tool retries.
	w.addGuardProbe(t, readonlyQuery, "probe_retries", func(ctx context.Context, entities *store.Store, _ bool) error {
		if err := w.writeInTransaction(ctx, entities); err == nil {
			return errors.New("the first write was not refused")
		}
		if _, err := admin.Exec(ctx, `SELECT pg_terminate_backend($1, 10000)`, second); err != nil {
			return err
		}
		if err := w.writeInTransaction(ctx, entities); err == nil || strings.Contains(err.Error(), guardRefusal) {
			return fmt.Errorf("the connection was not lost: %v", err)
		}
		return w.writeInTransaction(ctx, entities)
	})
	before := w.readonlySnap(t, cred.ID)
	_, failure := w.readonlyCall(t, readonlyQuery, narrow, "probe_retries", map[string]any{"write": true})
	assert.Contains(t, failure, guardRefusal)
	assert.NotEqual(t, second, backend(t.Context()))
	assert.Empty(t, readonlyDiff(before, w.readonlySnap(t, cred.ID)))
}

// ── krill's own tools ───────────────────────────────────────────────────────

// A real tool is made to write by replacing a table it reads with a view that
// writes when one particular product is read.
func TestReadonlyGuard_CoversKrillsOwnTools(t *testing.T) {
	w := newEndpointWorld(t)
	quiet, err := w.entities.Products().Create(t.Context(), w.world.Product.ScopeID, "quiet", "reading it writes nothing")
	require.NoError(t, err)
	_, err = w.pool.Exec(t.Context(), fmt.Sprintf(`
		CREATE TABLE guard_probe (n INT);
		CREATE FUNCTION guard_write(id UUID) RETURNS BOOLEAN LANGUAGE plpgsql VOLATILE AS $$
		BEGIN
			IF id = '%s' THEN INSERT INTO guard_probe VALUES (1); END IF;
			RETURN true;
		END $$;
		ALTER TABLE product RENAME TO product_base;
		CREATE VIEW product AS SELECT * FROM product_base WHERE guard_write(id)`, w.world.Product.ID))
	require.NoError(t, err)
	w.pool.Reset()
	logged := captureGuardLog(t)

	const tool = "get_product_current_state"
	for _, query := range []string{readonlyQuery, "?mode=readonly&personas=design", "", "?personas=design"} {
		t.Run("/mcp"+query, func(t *testing.T) {
			token, cred := w.mintBound(t, "swarm_operator", w.url(query))
			before := w.readonlySnap(t, cred.ID)
			_, failure := w.readonlyCall(t, query, token, tool, map[string]any{"id": quiet.ID})
			assert.Empty(t, failure)
			require.Empty(t, readonlyDiff(before, w.readonlySnap(t, cred.ID)), "only the other argument writes")

			_, failure = w.readonlyCall(t, query, token, tool, map[string]any{"id": w.world.Product.ID})
			diff := readonlyDiff(before, w.readonlySnap(t, cred.ID))
			if strings.Contains(query, "readonly") {
				assert.Contains(t, failure, guardRefusal)
				assert.Equal(t, []string{tool}, logged.takeErrors(t))
				assert.Empty(t, diff)
			} else {
				assert.Empty(t, failure)
				assert.NotEmpty(t, diff)
			}
		})
	}
}

// guardTracer records, while on, each statement sent outside a transaction
// begun by the read-only store.
type guardTracer struct {
	mu        sync.Mutex
	on        bool
	guarded   int
	unguarded []string
}

func (g *guardTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case !g.on || conn.PgConn().TxStatus() != 'I':
	case strings.HasPrefix(data.SQL, "BEGIN READ ONLY;"):
		g.guarded++
	case !strings.Contains(data.SQL, "mcp_bound_credential"): // checking the token
		g.unguarded = append(g.unguarded, data.SQL)
	}
	return ctx
}

func (g *guardTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// record returns what f's statements were: how many transactions were
// read-only, and which statements were in none.
func (g *guardTracer) record(f func()) (guarded int, unguarded []string) {
	set := func(on bool) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.on = on; on {
			g.guarded, g.unguarded = 0, nil
		}
	}
	set(true)
	f()
	set(false)
	return g.guarded, g.unguarded
}

// Every read-only tool, at every read-only URL, must reach the database only
// through the read-only store. A tool added later is covered as it is listed.
func TestReadonlyGuard_NoToolReachesTheDatabaseUnguarded(t *testing.T) {
	tracer := &guardTracer{}
	w := newEndpointWorld(t, func(cfg *pgxpool.Config) { cfg.ConnConfig.Tracer = tracer })
	args := seedReadonlyArgs(t, w)

	personas := []string{"spec", "design", "work", "ops"}
	for bits := range 1 << len(personas) {
		query := readonlyQuery
		var named []string
		for i, persona := range personas {
			if bits&(1<<i) != 0 {
				named = append(named, persona)
			}
		}
		if len(named) > 0 {
			query += "&personas=" + strings.Join(named, ",")
		}
		filter, err := mcpurl.ParseFilter(strings.TrimPrefix(query, "?"))
		require.NoError(t, err)
		query = "?" + filter.Query()
		token, _ := w.mintBound(t, "swarm_operator", w.url(query))
		raw, rpcError := w.readonlyRPC(t, query, token, "tools/list", map[string]any{})
		require.Empty(t, rpcError)
		var list struct {
			Tools []readonlyTool `json:"tools"`
		}
		require.NoError(t, json.Unmarshal(raw, &list))
		require.NotEmpty(t, list.Tools)
		for _, tool := range list.Tools {
			argSets, err := args.calls(tool)
			require.NoError(t, err, tool.Name)
			guarded, unguarded := tracer.record(func() {
				for _, argSet := range argSets {
					_, failure := w.readonlyCall(t, query, token, tool.Name, argSet)
					assert.Empty(t, failure, "%s at %s", tool.Name, query)
				}
			})
			assert.NotZero(t, guarded, "%s at %s never used the database", tool.Name, query)
			assert.Empty(t, unguarded, "%s at %s", tool.Name, query)
		}
	}

	// The tracer does notice a tool that uses the normal store.
	token, _ := w.mintBound(t, "swarm_operator", w.url(""))
	_, unguarded := tracer.record(func() {
		_, failure := w.readonlyCall(t, "", token, "get_product_slice", map[string]any{"id": w.world.Product.ID})
		assert.Empty(t, failure)
	})
	assert.NotEmpty(t, unguarded)
}

// ── what the guard must not affect ──────────────────────────────────────────

func TestReadonlyGuard_LastUsedTimeIsStillRecorded(t *testing.T) {
	w := newEndpointWorld(t)
	token, cred := w.mintBound(t, "swarm_operator", w.url(readonlyQuery))
	_, err := w.pool.Exec(t.Context(), `UPDATE mcp_bound_credential SET last_used_at = NULL WHERE id = $1`, cred.ID)
	require.NoError(t, err)
	_, failure := w.readonlyCall(t, readonlyQuery, token, "get_scope", map[string]any{})
	require.Empty(t, failure)
	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		var used *time.Time
		assert.NoError(c, w.pool.QueryRow(context.Background(), `SELECT last_used_at FROM mcp_bound_credential WHERE id = $1`, cred.ID).Scan(&used))
		assert.NotNil(c, used)
	}, 10*time.Second, 50*time.Millisecond)
}

func TestReadonlyGuard_OtherURLsStillWrite(t *testing.T) {
	w := newEndpointWorld(t)
	args := seedReadonlyArgs(t, w)
	session, task := args.values["krill_session_id"][0], args.values["task_id"][0]

	// Read-only servers exist and have been used before the others write.
	narrow, _ := w.mintBound(t, "swarm_operator", w.url(readonlyQuery))
	_, failure := w.readonlyCall(t, readonlyQuery, narrow, "get_scope", map[string]any{})
	require.Empty(t, failure)

	for persona, call := range map[string]struct {
		tool string
		args map[string]any
	}{
		"design": {"set_product_current_state", map[string]any{"id": args.unbucketed}},
		"work":   {"record_note", map[string]any{"task_id": task, "kind": "comment", "body": "written"}},
		"ops":    {"escalate_task", map[string]any{"task_id": task, "reason": "written"}},
	} {
		for _, query := range []string{"?personas=" + persona, "/" + persona} {
			t.Run("/mcp"+query, func(t *testing.T) {
				caller, token := uuid.Nil, ""
				if strings.HasPrefix(query, "/") {
					token = w.mintUnbound(t)
				} else {
					bound, cred := w.mintBound(t, "swarm_operator", w.url(query))
					caller, token = cred.ID, bound
				}
				call.args["krill_session_id"] = session
				if persona == "design" {
					call.args["current_state"] = "written at " + query
				}
				if persona == "ops" { // each task can be escalated once
					call.args["task_id"] = w.freshTask(t, session, task)
				}
				table := map[string]string{"design": "product", "work": "task_note", "ops": "task"}[persona]
				before := w.readonlySnap(t, caller)
				_, failure := w.readonlyCall(t, query, token, call.tool, call.args)
				assert.Empty(t, failure)
				assert.Contains(t, strings.Join(readonlyDiff(before, w.readonlySnap(t, caller)), "\n"), "public."+table+" ")
			})
		}
	}
	// The spec set has no tool that writes; it must still answer.
	unbound := w.mintUnbound(t)
	_, failure = w.readonlyCall(t, "/spec", unbound, "get_product_slice", map[string]any{"id": w.world.Product.ID})
	assert.Empty(t, failure)
}

// freshTask creates a task beside the existing one and returns its id.
func (w *endpointWorld) freshTask(t *testing.T, session, beside any) any {
	t.Helper()
	var container uuid.UUID
	require.NoError(t, w.pool.QueryRow(t.Context(), `SELECT milestone_id FROM task WHERE id = $1`, beside).Scan(&container))
	token, _ := w.mintBound(t, "swarm_operator", w.url(""))
	result, failure := w.readonlyCall(t, "", token, "create_task", map[string]any{"krill_session_id": session, "milestone_id": container,
		"title": "fresh", "body": "fresh", "lane_sequence": []any{"Implementation", "Done"}, "starting_lane": "Implementation"})
	require.Empty(t, failure)
	return result["id"]
}

// ── failing closed ──────────────────────────────────────────────────────────

// The server is made to misreport the transaction by a function that hides
// Postgres's own current_setting.
func TestReadonlyGuard_FailsClosedWhenItCannotBeConfirmed(t *testing.T) {
	w := newEndpointWorld(t, func(cfg *pgxpool.Config) {
		cfg.ConnConfig.RuntimeParams["search_path"] = "public, pg_catalog"
	})
	report := func(value string) {
		_, err := w.pool.Exec(t.Context(), `CREATE OR REPLACE FUNCTION public.current_setting(TEXT) RETURNS TEXT LANGUAGE sql STABLE AS $$ SELECT '`+value+`'::TEXT $$`)
		require.NoError(t, err)
	}
	report("off")

	ran := false
	w.addGuardProbe(t, readonlyQuery, "probe_write", func(ctx context.Context, entities *store.Store, _ bool) error {
		ran = true
		err := w.writeInTransaction(ctx, entities)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "25006" {
			return errors.New("the write was sent to the database")
		}
		return err
	})
	narrow, cred := w.mintBound(t, "swarm_operator", w.url(readonlyQuery))
	wide, _ := w.mintBound(t, "swarm_operator", w.url(""))
	product := map[string]any{"id": w.world.Product.ID}

	before := w.readonlySnap(t, cred.ID)
	for tool, toolArgs := range map[string]map[string]any{
		"get_scope": {}, "get_product_slice": product, "probe_write": {"write": true},
	} {
		_, failure := w.readonlyCall(t, readonlyQuery, narrow, tool, toolArgs)
		assert.Contains(t, failure, "begin confirmed read-only transaction", tool)
	}
	assert.True(t, ran)
	assert.Empty(t, readonlyDiff(before, w.readonlySnap(t, cred.ID)))

	_, failure := w.readonlyCall(t, "", wide, "get_product_slice", product)
	assert.Empty(t, failure, "the unfiltered URL still reads")
	_, failure = w.readonlyCall(t, "", wide, "init_session", map[string]any{})
	assert.Empty(t, failure, "the unfiltered URL still writes")

	report("on")
	_, failure = w.readonlyCall(t, readonlyQuery, narrow, "get_product_slice", product)
	assert.Empty(t, failure, "it recovers without a restart")
}
