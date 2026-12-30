package llm

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func webSearchRequest(tools []ToolDefinition, search *WebSearchOptions) Request {
	return Request{
		Model:     "openai/gpt-4o",
		Messages:  []Message{{Role: RoleUser, Content: "news"}},
		Tools:     tools,
		WebSearch: search,
	}
}

func sentTools(t *testing.T, req Request) []any {
	t.Helper()
	stub := &stubTransport{body: completeFixture}
	if _, err := newStubClient(stub).Complete(context.Background(), req); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	tools, _ := stub.lastBody["tools"].([]any)
	return tools
}

var wantWebSearchTool = map[string]any{
	"type": "openrouter:web_search",
	"parameters": map[string]any{
		"engine":              "exa",
		"max_uses":            float64(3),
		"max_results":         float64(5),
		"search_context_size": "low",
	},
}

func TestComplete_WebSearch_SentWithoutFunctionTools(t *testing.T) {
	tools := sentTools(t, webSearchRequest(nil, &WebSearchOptions{MaxSearches: 3}))
	if !reflect.DeepEqual(tools, []any{wantWebSearchTool}) {
		t.Fatalf("tools = %#v", tools)
	}
}

func TestComplete_WebSearch_AppendedAfterFunctionTools(t *testing.T) {
	fn := []ToolDefinition{{Name: "get_weather", Parameters: map[string]any{"type": "object"}}}
	tools := sentTools(t, webSearchRequest(fn, &WebSearchOptions{MaxSearches: 3}))
	if len(tools) != 2 || tools[0].(map[string]any)["type"] != "function" || !reflect.DeepEqual(tools[1], wantWebSearchTool) {
		t.Fatalf("tools = %#v", tools)
	}
}

func TestComplete_WebSearchOff_SendsNoSearchTool(t *testing.T) {
	stub := &stubTransport{body: completeFixture}
	if _, err := newStubClient(stub).Complete(context.Background(), webSearchRequest(nil, nil)); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	for _, key := range []string{"tools", "plugins", "web_search_options"} {
		if _, ok := stub.lastBody[key]; ok {
			t.Errorf("body has %q with search off: %#v", key, stub.lastBody)
		}
	}
	if m, _ := stub.lastBody["model"].(string); strings.Contains(m, ":online") {
		t.Errorf("model = %q", m)
	}
}

func completeWith(t *testing.T, message, usage string) Response {
	t.Helper()
	stub := &stubTransport{body: `{"id":"g","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":` +
		message + `}],"usage":` + usage + `}`}
	resp, err := newStubClient(stub).Complete(context.Background(), webSearchRequest(nil, &WebSearchOptions{MaxSearches: 1}))
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	return resp
}

func TestComplete_WebSearch_ParsesSourcesAndCount(t *testing.T) {
	resp := completeWith(t, `{"role":"assistant","content":"x","annotations":[
		{"type":"url_citation","url_citation":{"url":"https://a.example","title":"A","start_index":0,"end_index":1}},
		{"type":"url_citation","url_citation":{"url":"https://b.example","title":"B","start_index":0,"end_index":1}},
		{"type":"url_citation","url_citation":{"url":"https://a.example","title":"A again","start_index":1,"end_index":2}},
		{"type":"file","file":{"hash":"h"}}]}`,
		`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"server_tool_use_details":{"web_search_requests":2,"tool_calls_requested":2}}`)

	want := []Source{{URL: "https://a.example", Title: "A"}, {URL: "https://b.example", Title: "B"}}
	if !reflect.DeepEqual(resp.Message.Sources, want) {
		t.Errorf("Sources = %#v", resp.Message.Sources)
	}
	if got := resp.Usage.WebSearchRequests; got == nil || *got != 2 {
		t.Errorf("WebSearchRequests = %v, want 2", got)
	}
}

func TestComplete_WebSearchRequests_NilWhenNotReportedZeroWhenZero(t *testing.T) {
	message := `{"role":"assistant","content":"x"}`
	for name, usage := range map[string]string{
		"no details":    `{"prompt_tokens":1}`,
		"null details":  `{"prompt_tokens":1,"server_tool_use_details":null}`,
		"other counter": `{"prompt_tokens":1,"server_tool_use_details":{"tool_calls_requested":1}}`,
	} {
		if got := completeWith(t, message, usage).Usage.WebSearchRequests; got != nil {
			t.Errorf("%s: WebSearchRequests = %d, want nil", name, *got)
		}
	}
	got := completeWith(t, message, `{"server_tool_use_details":{"web_search_requests":0}}`).Usage.WebSearchRequests
	if got == nil || *got != 0 {
		t.Errorf("WebSearchRequests = %v, want 0", got)
	}
}

func TestComplete_WebSearch_ParsesWebSearchCitations(t *testing.T) {
	resp := completeWith(t, `{"role":"assistant","content":"x","annotations":[
		{"type":"web_search_citation","web_search_citation":{"url":"https://a.example","title":"A","cited_text":"c"}},
		{"type":"url_citation","url_citation":{"url":"https://a.example","title":"A again","start_index":0,"end_index":1}},
		{"type":"url_citation","url_citation":{"url":"https://b.example","title":"B","start_index":0,"end_index":1}},
		{"type":"web_search_citation","web_search_citation":{"url":"https://b.example","title":"B again"}},
		{"type":"web_search_citation","web_search_citation":{"url":"https://c.example","title":null}},
		{"type":"web_search_citation","web_search_citation":{"url":"","title":"no url"}}]}`,
		`{"prompt_tokens":1}`)

	want := []Source{{URL: "https://a.example", Title: "A"}, {URL: "https://b.example", Title: "B"}, {URL: "https://c.example"}}
	if !reflect.DeepEqual(resp.Message.Sources, want) {
		t.Errorf("Sources = %#v, want %#v", resp.Message.Sources, want)
	}
}
