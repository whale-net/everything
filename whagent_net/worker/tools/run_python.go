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
		"Path(\"/out/...\").write_text(...)) for file I/O; built-in open() is not supported.",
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
