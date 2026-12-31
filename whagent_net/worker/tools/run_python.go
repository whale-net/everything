package tools

import "github.com/whale-net/everything/whagent_net/llm"

// RunPythonName is the reserved built-in tool name for sandboxed Python
// execution against session artifacts via libs/go/monty.
const RunPythonName = "run_python"

var runPythonDefinition = llm.ToolDefinition{
	Name: RunPythonName,
	Description: "Execute a sandboxed Python snippet against staged session artifacts. " +
		"Referenced input artifacts are mounted read-only under /in/... and files " +
		"written under /out/... are persisted as new session artifacts. " +
		"Use pathlib.Path (for example Path(\"/in/...\").read_text() and " +
		"Path(\"/out/...\").write_text(...)) for file I/O; built-in open() is not supported. " +
		"Monty is a Python subset: bytearray, struct and zlib are unavailable, and " +
		"bytes(...) converts strings only; prefer text formats and str.encode(). " +
		"Inside the sandbox list_tools() returns the agent's allowlisted MCP tools, " +
		"describe_tool(name) returns one tool's description and parameter schema, and " +
		"call_tool(name, args) invokes it with a dict of arguments and returns a dict " +
		"with content and is_error (plus artifact_id, virtual_path, preview, and " +
		"size_bytes when an oversized result is offloaded under /in/subcalls/...).",
	Parameters: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"code": map[string]any{
				"type":        "string",
				"description": "Python source code to execute in the Monty sandbox.",
			},
			"input_artifact_ids": map[string]any{
				"type":        "array",
				"description": "Optional list of session artifact UUIDs to stage read-only under /in/...",
				"items": map[string]any{
					"type": "string",
				},
			},
			"input_context_ids": map[string]any{
				"type":        "array",
				"description": "Optional list of immutable context record UUIDs to mount read-only under /in/context/<id>.",
				"items": map[string]any{
					"type": "string",
				},
			},
		},
		"required": []string{"code"},
	},
}

// RunPythonDefinition returns the built-in run_python tool definition.
// The returned value is built once at init so repeated calls are byte-identical
// for prompt-cache stability.
func RunPythonDefinition() llm.ToolDefinition {
	return runPythonDefinition
}
