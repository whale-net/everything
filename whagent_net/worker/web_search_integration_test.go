//go:build integration

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
)

// A searching call that answers with only a tool call still stores its
// sources on the loop iteration's assistant message.
func TestActivities_WebSearch_SourcesCommittedOnToolOnlyResponse(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)

	var sent map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sent)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"g","object":"chat.completion","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,
			"tool_calls":[{"id":"call-1","type":"function","function":{"name":"lookup","arguments":"{}"}}],
			"annotations":[{"type":"url_citation","url_citation":{"url":"https://a.example","title":"A","start_index":0,"end_index":0}}]}}],
			"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"cost":0.01}}`))
	}))
	t.Cleanup(ts.Close)
	a := &Activities{Store: store, LLM: llm.NewClient("k", ts.URL)}

	payload, err := marshalMessagePayload(llm.Message{Role: llm.RoleUser, Content: "news"})
	require.NoError(t, err)
	ev, err := store.Transcript().Append(ctx, sess.SessionID, 1, events.EventTypeUserMessage, payload)
	require.NoError(t, err)

	called, err := a.CallModel(ctx, CallModelInput{
		SessionID: sess.SessionID, Turn: 1, EventIDs: []uuid.UUID{ev.EventID},
		Model: "test-model", WebSearch: &llm.WebSearchOptions{MaxSearches: 2},
	})
	require.NoError(t, err)
	require.Len(t, sent["tools"], 1)

	_, err = a.CommitToolLoopIteration(ctx, CommitToolLoopIterationInput{
		SessionID: sess.SessionID, Turn: 1, Model: "test-model", Response: called.Response,
	})
	require.NoError(t, err)

	var stored string
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT payload->'sources' FROM transcript_event WHERE session_id = $1 AND type = 'assistant_message:0'
	`, sess.SessionID).Scan(&stored))
	assert.JSONEq(t, `[{"url":"https://a.example","title":"A"}]`, stored)
}
