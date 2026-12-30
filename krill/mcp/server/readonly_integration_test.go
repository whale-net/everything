//go:build integration

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/mcpurl"
)

const readonlyQuery = "?mode=readonly"

// ── detecting a change ──────────────────────────────────────────────────────

// readonlySnapshot is every row of every table, as text, by table name.
type readonlySnapshot map[string][]string

// readonlySnap reads all tables the database has now, so a table added by a
// later migration is covered. It leaves out one value only: last_used_at on
// the row of caller, the credential making the calls.
func (w *endpointWorld) readonlySnap(t *testing.T, caller uuid.UUID) readonlySnapshot {
	t.Helper()
	rows, err := w.pool.Query(t.Context(), `
		SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'r' AND n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%'`)
	require.NoError(t, err)
	tables, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pgx.Identifier, error) {
		var schemaName, table string
		err := row.Scan(&schemaName, &table)
		return pgx.Identifier{schemaName, table}, err
	})
	require.NoError(t, err)

	snap := readonlySnapshot{}
	var selects []string
	for _, table := range tables {
		name := strings.Join(table, ".")
		snap[name] = nil
		row := `to_jsonb(r)`
		if name == "public.mcp_bound_credential" {
			row = fmt.Sprintf(`CASE WHEN r.id = '%s' THEN to_jsonb(r) - 'last_used_at' ELSE to_jsonb(r) END`, caller)
		}
		selects = append(selects, fmt.Sprintf(`SELECT '%s' AS name, (%s)::text AS body FROM %s r`, name, row, table.Sanitize()))
	}
	require.Contains(t, snap, "public.mcp_bound_credential")

	rows, err = w.pool.Query(t.Context(), strings.Join(selects, " UNION ALL ")+" ORDER BY name, body")
	require.NoError(t, err)
	var name, body string
	_, err = pgx.ForEachRow(rows, []any{&name, &body}, func() error {
		snap[name] = append(snap[name], body)
		return nil
	})
	require.NoError(t, err)
	return snap
}

// readonlyDiff describes each row and table that differs, or is empty.
func readonlyDiff(before, after readonlySnapshot) []string {
	var out []string
	for table := range before {
		if _, ok := after[table]; !ok {
			out = append(out, "table dropped: "+table)
		}
	}
	for table, rows := range after {
		old, ok := before[table]
		if !ok {
			out = append(out, "table created: "+table)
		}
		count := map[string]int{}
		for _, row := range rows {
			count[row]++
		}
		for _, row := range old {
			count[row]--
		}
		for row, n := range count {
			if n > 0 {
				out = append(out, table+" gained "+row)
			} else if n < 0 {
				out = append(out, table+" lost "+row)
			}
		}
	}
	slices.Sort(out)
	return out
}

// ── calling a tool ──────────────────────────────────────────────────────────

// readonlyRPC posts one call on a connection of its own and returns the
// JSON-RPC reply. The SDK client is avoided because it stops sending after a
// refused call, which would look like a call that changed nothing.
func (w *endpointWorld) readonlyRPC(t *testing.T, query, token, method string, params any) (result json.RawMessage, rpcError string) {
	t.Helper()
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	resp, body := w.post(t, w.url(query), token, method, string(raw), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	for line := range strings.Lines(body) {
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			body = data
		}
	}
	var reply struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &reply), body)
	require.Equal(t, 1, reply.ID, "the reply must be to this call: %s", body)
	if reply.Error != nil {
		return nil, reply.Error.Message
	}
	require.NotEmpty(t, reply.Result, body)
	return reply.Result, ""
}

// readonlyCall calls a tool and returns its structured result, or why it
// failed.
func (w *endpointWorld) readonlyCall(t *testing.T, query, token, tool string, args map[string]any) (map[string]any, string) {
	t.Helper()
	raw, rpcError := w.readonlyRPC(t, query, token, "tools/call", map[string]any{"name": tool, "arguments": args})
	if rpcError != "" {
		return nil, rpcError
	}
	var result struct {
		IsError    bool            `json:"isError"`
		Content    json.RawMessage `json:"content"`
		Structured map[string]any  `json:"structuredContent"`
	}
	require.NoError(t, json.Unmarshal(raw, &result))
	if result.IsError {
		return nil, string(result.Content)
	}
	if result.Structured == nil {
		return nil, "no structured result"
	}
	return result.Structured, ""
}

// readonlyTool is one tool as tools/list publishes it.
type readonlyTool struct {
	Name        string `json:"name"`
	InputSchema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	} `json:"inputSchema"`
	OutputSchema struct {
		Properties map[string]any `json:"properties"`
	} `json:"outputSchema"`
}

func (w *endpointWorld) readonlyTools(t *testing.T, token string) []readonlyTool {
	t.Helper()
	raw, rpcError := w.readonlyRPC(t, readonlyQuery, token, "tools/list", map[string]any{})
	require.Empty(t, rpcError)
	var list struct {
		Tools      []readonlyTool `json:"tools"`
		NextCursor string         `json:"nextCursor"`
	}
	require.NoError(t, json.Unmarshal(raw, &list))
	require.Empty(t, list.NextCursor, "the tool list must be complete")
	require.NotEmpty(t, list.Tools)
	return list.Tools
}

// ── choosing arguments ──────────────────────────────────────────────────────

// readonlyArgs maps argument names, not tools, to seeded values. A tool with
// an argument that is not here fails the test.
type readonlyArgs struct {
	// values holds the alternatives to try for one argument, preferred first.
	values map[string][]any
	// linked holds arguments that only make sense together, keyed by the one
	// that decides the others.
	linked map[string][]map[string]any
	// ids holds the alternatives for the argument named just "id", by the
	// entity its description or the tool's name mentions.
	ids map[string][]any
	// unbucketed is a product with no backlog bucket.
	unbucketed uuid.UUID
}

// idsFor picks the values for tool's "id" by the longest entity name found.
func (a readonlyArgs) idsFor(tool readonlyTool) []any {
	for _, text := range []string{tool.InputSchema.Properties["id"].Description, tool.Name} {
		text = strings.NewReplacer(" ", "", "_", "").Replace(strings.ToLower(text))
		best := ""
		for noun := range a.ids {
			if strings.Contains(text, noun) && len(noun) > len(best) {
				best = noun
			}
		}
		if best != "" {
			return a.ids[best]
		}
	}
	return nil
}

// calls returns the argument sets to call tool with: every argument given,
// then each alternative value in turn, then only the required arguments.
func (a readonlyArgs) calls(tool readonlyTool) ([]map[string]any, error) {
	props := tool.InputSchema.Properties
	var axes [][]map[string]any
	placed := map[string]bool{}
	for key, bundles := range a.linked {
		if _, ok := props[key]; !ok {
			continue
		}
		var axis []map[string]any
		for _, bundle := range bundles {
			alternative := map[string]any{}
			for name, value := range bundle {
				if _, ok := props[name]; ok {
					alternative[name], placed[name] = value, true
				}
			}
			axis = append(axis, alternative)
		}
		axes = append(axes, axis)
	}
	for _, name := range slices.Sorted(maps.Keys(props)) {
		if placed[name] {
			continue
		}
		values := a.values[name]
		if name == "id" {
			values = a.idsFor(tool)
		}
		if name == "page_token" {
			if _, paged := tool.OutputSchema.Properties["next_token"]; paged {
				continue // only a prior page has a valid one: see readonlySweep
			}
			values = []any{"unused"}
		}
		if len(values) == 0 {
			return nil, fmt.Errorf("no value for argument %q: seed one and add it to seedReadonlyArgs", name)
		}
		var axis []map[string]any
		for _, value := range values {
			axis = append(axis, map[string]any{name: value})
		}
		axes = append(axes, axis)
	}

	full, minimal := map[string]any{}, map[string]any{}
	for _, axis := range axes {
		maps.Copy(full, axis[0])
	}
	for _, name := range tool.InputSchema.Required {
		minimal[name] = full[name]
	}
	out := []map[string]any{full}
	for _, axis := range axes {
		for _, alternative := range axis[1:] {
			args := maps.Clone(full)
			for name := range axis[0] {
				delete(args, name)
			}
			maps.Copy(args, alternative)
			out = append(out, args)
		}
	}
	return append(out, minimal), nil
}

// readonlyHasData reports whether a result shows seeded data: a query that
// matched nothing gives only empty lists and zero counts.
func readonlyHasData(result map[string]any) bool {
	onlyText := true
	for _, value := range result {
		switch v := value.(type) {
		case []any:
			onlyText = false
			if len(v) > 0 {
				return true
			}
		case float64:
			onlyText = false
			if v != 0 {
				return true
			}
		case map[string]any:
			onlyText = false
			if len(v) > 0 {
				return true
			}
		}
	}
	return onlyText && len(result) > 0
}

// readonlySweep calls every tool the read-only URL lists and returns, by
// tool, how many calls succeeded and everything wrong with it.
func (w *endpointWorld) readonlySweep(t *testing.T, args readonlyArgs) (called map[string]int, problems map[string][]string) {
	t.Helper()
	token, cred := w.mintBound(t, "swarm_operator", w.url(readonlyQuery))
	called, problems = map[string]int{}, map[string][]string{}

	before := w.readonlySnap(t, cred.ID)
	for _, tool := range w.readonlyTools(t, token) {
		report := func(format string, a ...any) {
			problems[tool.Name] = append(problems[tool.Name], fmt.Sprintf(format, a...))
		}
		call := func(args map[string]any) map[string]any {
			result, failure := w.readonlyCall(t, readonlyQuery, token, tool.Name, args)
			if failure != "" {
				report("call failed with %v: %s", args, failure)
			} else {
				called[tool.Name]++
			}
			after := w.readonlySnap(t, cred.ID)
			if diff := readonlyDiff(before, after); len(diff) > 0 {
				report("changed the database with %v:\n%s", args, strings.Join(diff, "\n"))
			}
			before = after
			return result
		}

		argSets, err := args.calls(tool)
		if err != nil {
			report("not called: %v", err)
			continue
		}
		sawData, sawNextPage := false, false
		for _, argSet := range argSets {
			result := call(argSet)
			sawData = sawData || readonlyHasData(result)
			if next, _ := result["next_token"].(string); next != "" {
				sawNextPage = true
				argSet = maps.Clone(argSet)
				argSet["page_token"] = next
				call(argSet)
			}
		}
		if !sawData {
			report("no call returned any data: seed a row it finds")
		}
		_, paged := tool.OutputSchema.Properties["next_token"]
		if _, takesToken := tool.InputSchema.Properties["page_token"]; paged && takesToken && !sawNextPage {
			report("no call returned a second page: seed more rows it finds")
		}
	}
	return called, problems
}

// ── seeding ─────────────────────────────────────────────────────────────────

// seedReadonlyArgs seeds a row for each thing a read tool looks up, using
// krill's own write tools, and returns the arguments that find them.
func seedReadonlyArgs(t *testing.T, w *endpointWorld) readonlyArgs {
	t.Helper()
	token, _ := w.mintBound(t, "swarm_operator", w.url(""))
	do := func(tool string, args map[string]any) map[string]any {
		result, failure := w.readonlyCall(t, "", token, tool, args)
		require.Empty(t, failure, "seeding with %s", tool)
		return result
	}
	session := do("init_session", map[string]any{})["session_id"].(string)
	write := func(tool string, args map[string]any) map[string]any {
		args["krill_session_id"] = session
		return do(tool, args)
	}
	create := func(tool string, args map[string]any) string {
		id, ok := write(tool, args)["id"].(string)
		require.True(t, ok, tool)
		return id
	}

	product, feature := w.world.Product.ID.String(), w.world.Feature.ID.String()
	featureSet, requirement := w.world.FeatureSet.ID.String(), w.world.Requirement.ID.String()
	decision, scope := w.world.Decision.ID.String(), w.world.Product.ScopeID.String()
	unbucketed := create("create_product", map[string]any{"name": "no-bucket", "vision": "has no backlog bucket"})

	otherMilestone := create("create_milestone", map[string]any{"product_id": unbucketed, "name": "M1", "outcome": "seeded"})

	write("set_product_current_state", map[string]any{"id": product, "current_state": "seeded"})
	write("add_lb_protects", map[string]any{"decision_id": decision, "feature_id": feature})
	create("create_persona", map[string]any{"product_id": product, "name": "Operator"})
	voided := create("create_persona", map[string]any{"product_id": product, "name": "Voided"})
	write("void_entity", map[string]any{"entity_kind": "persona", "entity_id": voided})
	create("create_non_goal", map[string]any{"product_id": product, "kind": "permanent", "name": "Never"})
	promoted := create("create_non_goal", map[string]any{"product_id": product, "kind": "deferred", "name": "Not yet"})
	write("resolve_non_goal", map[string]any{"non_goal_id": promoted, "outcome": "promote"})

	designSession := create("open_design_session", map[string]any{"product_id": product, "opening_submission": "seeded"})
	write("append_revision_event", map[string]any{
		"design_session_id": designSession, "event_type": "draft", "verified_against": "seed",
		"entity_deltas": []any{map[string]any{"entity_id": feature, "change": "updated", "summary_line": "seeded"}},
		"open_questions_delta": map[string]any{"resolved": []any{}, "opened": []any{
			map[string]any{"question_id": "Q1", "blocking": true, "text": "seeded?"},
		}},
	})

	milestone := create("create_milestone", map[string]any{"product_id": product, "name": "M1", "outcome": "seeded", "fr_budget": 5})
	write("add_delivers", map[string]any{"milestone_id": milestone, "entity_ids": []any{feature, requirement}})
	write("add_must_not_foreclose", map[string]any{"milestone_id": milestone, "entity_id": decision})
	write("add_deferral", map[string]any{"milestone_id": milestone, "body": "later", "destination": "M2"})
	write("add_ships_alongside", map[string]any{"milestone_id": milestone, "body": "alongside"})
	milepebble := create("create_milepebble", map[string]any{"milestone_id": milestone, "name": "MP1", "outcome": "seeded"})
	write("add_milepebble_scope", map[string]any{"milepebble_id": milepebble, "entity_id": requirement})
	for _, container := range []string{milestone, milepebble} {
		write("set_milestone_status", map[string]any{"milestone_id": container, "status": "in design", "note": "seeded"})
	}

	task := func(title string) string {
		return create("create_task", map[string]any{"milestone_id": milepebble, "title": title, "body": "seeded",
			"lane_sequence": []any{"Implementation", "Done"}, "starting_lane": "Implementation"})
	}
	claim := func(id string) string {
		payload := write("claim_task", map[string]any{"task_id": id})
		return payload["task"].(map[string]any)["current_claim"].(map[string]any)["claim_id"].(string)
	}
	// Two of each state a list pages through, so that a second page exists.
	taskIDs := []any{}
	for i := range 2 {
		claimed, cancelled, escalated := task(fmt.Sprint("claimed ", i)), task(fmt.Sprint("cancelled ", i)), task(fmt.Sprint("escalated ", i))
		claim(claimed)
		write("cancel_task", map[string]any{"task_id": cancelled, "reason": "seeded"})
		write("escalate_task", map[string]any{"task_id": escalated, "reason": "seeded"})
		for _, target := range []map[string]any{{"task_id": claimed}, {"entity_kind": "feature", "entity_id": feature}} {
			target["kind"], target["body"] = "scope-note", fmt.Sprint("seeded note ", i)
			write("record_note", target)
		}
		taskIDs = append(taskIDs, claimed, cancelled, escalated)
	}
	done := task("done")
	write("complete_task", map[string]any{"task_id": done, "claim_id": claim(done), "verdict": "pass"})
	expired := task("lease expired")
	claim(expired)
	_, err := w.pool.Exec(t.Context(), `UPDATE task SET lease_expires_at = NOW() - INTERVAL '1 hour' WHERE id = $1`, expired)
	require.NoError(t, err)
	claimable := task("claimable")
	write("declare_task_dependencies", map[string]any{"task_id": claimable, "depends_on_task_ids": []any{done}})
	taskIDs = append([]any{claimable}, append(taskIDs, done, expired)...)

	kinds := []map[string]any{{"entity_kind": "feature", "entity_id": feature}}
	for kind, id := range map[string]string{
		"product": product, "feature_set": featureSet, "requirement": requirement, "load_bearing_decision": decision,
	} {
		kinds = append(kinds, map[string]any{"entity_kind": kind, "entity_id": id})
	}

	return readonlyArgs{
		values: map[string][]any{
			// These two are only for writes wrongly offered as reads, so
			// that such a tool runs and is caught by what it changed.
			"krill_session_id": {session},
			"task_id":          {claimable},

			"scope_id":    {scope},
			"product_id":  {product, unbucketed},
			"feature_id":  {feature},
			"lane":        {"Implementation", "Done"},
			"only_stuck":  {true, false},
			"reason":      {"manual", "attempt-cap", "thrash-cap"},
			"statuses":    {[]string{"in design"}, []string{"shipped"}},
			"view":        {"summary"},
			"blocking":    {true, false},
			"kind":        {"scope-note", "comment"},
			"status":      {"noted", "closed"},
			"body_prefix": {"seeded"},
			"limit":       {1},
			"page_size":   {1},
		},
		linked: map[string][]map[string]any{
			"entity_kind": kinds,
			"milestone_id": {
				{"milestone_id": milestone, "product_id": product},
				{"milestone_id": milepebble, "product_id": product},
				{"milestone_id": otherMilestone, "product_id": unbucketed},
			},
			"scope": {
				{"scope": "incomplete"},
				{"scope": "milestone", "container_id": milestone},
				{"scope": "milepebble", "container_id": milepebble},
			},
		},
		ids: map[string][]any{
			"product": {product, unbucketed}, "featureset": {featureSet}, "feature": {feature},
			"requirement": {requirement}, "designsession": {designSession},
			"milestone": {milestone}, "milepebble": {milepebble}, "task": taskIDs,
		},
		unbucketed: uuid.MustParse(unbucketed),
	}
}

// ── tests ───────────────────────────────────────────────────────────────────

func TestReadonly_CallingEveryListedToolChangesNothing(t *testing.T) {
	w := newEndpointWorld(t)
	called, problems := w.readonlySweep(t, seedReadonlyArgs(t, w))
	for tool, found := range problems {
		t.Errorf("%s:\n%s", tool, strings.Join(found, "\n"))
	}
	t.Logf("successful calls by tool: %v", called)
}

func TestReadonly_ChangesAreDetectedAndRefusedCallsMakeNone(t *testing.T) {
	w := newEndpointWorld(t)
	args := seedReadonlyArgs(t, w)
	wide, wideCred := w.mintBound(t, "swarm_operator", w.url(""))
	narrow, narrowCred := w.mintBound(t, "swarm_operator", w.url(readonlyQuery))

	calls := map[string]map[string]any{
		"get_backlog":               {"product_id": args.unbucketed},
		"init_session":              {},
		"set_product_current_state": {"krill_session_id": args.values["krill_session_id"][0], "id": args.unbucketed, "current_state": "changed"},
	}
	for tool, toolArgs := range calls {
		t.Run(tool, func(t *testing.T) {
			before := w.readonlySnap(t, narrowCred.ID)
			_, failure := w.readonlyCall(t, readonlyQuery, narrow, tool, toolArgs)
			assert.Contains(t, failure, "unknown tool")
			assert.Empty(t, readonlyDiff(before, w.readonlySnap(t, narrowCred.ID)), "a refused call must write nothing")

			// The same call does write where the tool is offered.
			before = w.readonlySnap(t, wideCred.ID)
			_, failure = w.readonlyCall(t, "", wide, tool, toolArgs)
			require.Empty(t, failure)
			assert.NotEmpty(t, readonlyDiff(before, w.readonlySnap(t, wideCred.ID)))
		})
	}

	for name, tc := range map[string]struct {
		sql  string
		want string
	}{
		"update":                    {`UPDATE product SET vision = 'changed' WHERE name = 'no-bucket'`, "public.product lost"},
		"delete":                    {`DELETE FROM task_dependency`, "public.task_dependency lost"},
		"new table":                 {`CREATE TABLE readonly_probe (id INT)`, "table created: public.readonly_probe"},
		"another credential's use":  {`UPDATE mcp_bound_credential SET last_used_at = NOW() + INTERVAL '1 hour' WHERE id = '` + wideCred.ID.String() + `'`, "public.mcp_bound_credential"},
		"caller's other columns":    {`UPDATE mcp_bound_credential SET name = 'changed' WHERE id = '` + narrowCred.ID.String() + `'`, "public.mcp_bound_credential"},
		"caller's last use, exempt": {`UPDATE mcp_bound_credential SET last_used_at = NOW() + INTERVAL '1 hour' WHERE id = '` + narrowCred.ID.String() + `'`, ""},
	} {
		t.Run("detects "+name, func(t *testing.T) {
			before := w.readonlySnap(t, narrowCred.ID)
			tag, err := w.pool.Exec(t.Context(), tc.sql)
			require.NoError(t, err)
			if tag.Update() || tag.Delete() {
				require.NotZero(t, tag.RowsAffected())
			}
			diff := readonlyDiff(before, w.readonlySnap(t, narrowCred.ID))
			if tc.want == "" {
				assert.Empty(t, diff)
				return
			}
			assert.Contains(t, strings.Join(diff, "\n"), tc.want)
		})
	}
}

// A tool registered as read-only is swept without the test naming it, and one
// the sweep cannot vouch for is a problem rather than skipped.
func TestReadonly_NewlyRegisteredToolsAreSwept(t *testing.T) {
	w := newEndpointWorld(t)
	args := seedReadonlyArgs(t, w)

	filter, err := mcpurl.ParseFilter(strings.TrimPrefix(readonlyQuery, "?"))
	require.NoError(t, err)
	reg := server.NewReadOnlyRegistry(w.catalog.Server(filter))
	type output struct {
		Rows int64 `json:"rows"`
	}
	type product struct {
		ProductID string `json:"product_id"`
	}
	exec := func(sql string) mcp.ToolHandlerFor[product, output] {
		return func(ctx context.Context, _ *mcp.CallToolRequest, in product) (*mcp.CallToolResult, output, error) {
			tag, err := w.pool.Exec(ctx, sql, in.ProductID)
			return nil, output{Rows: tag.RowsAffected()}, err
		}
	}
	server.RegisterRead(reg, &mcp.Tool{Name: "probe_reads"}, exec(`SELECT 1 FROM product WHERE id = $1`))
	server.RegisterRead(reg, &mcp.Tool{Name: "probe_updates"}, exec(`UPDATE product SET vision = vision || '!' WHERE id = $1`))
	server.RegisterRead(reg, &mcp.Tool{Name: "probe_fails"}, exec(`SELECT 1 / 0 FROM product WHERE id = $1`))
	server.RegisterRead(reg, &mcp.Tool{Name: "probe_finds_nothing"}, exec(`SELECT 1 FROM product WHERE id = $1 AND false`))
	server.RegisterRead(reg, &mcp.Tool{Name: "probe_unknown_argument"},
		func(context.Context, *mcp.CallToolRequest, struct {
			Novel string `json:"novel,omitempty"`
		}) (*mcp.CallToolResult, output, error) {
			return nil, output{Rows: 1}, nil
		})

	called, problems := w.readonlySweep(t, args)
	assert.NotZero(t, called["probe_reads"])
	for tool, want := range map[string]string{
		"probe_updates":          "changed the database",
		"probe_fails":            "division by zero",
		"probe_finds_nothing":    "no call returned any data",
		"probe_unknown_argument": `no value for argument "novel"`,
	} {
		assert.Contains(t, strings.Join(problems[tool], "\n"), want, tool)
		delete(problems, tool)
	}
	assert.Empty(t, problems)
}
