-- Adds agent_definition.tool_result_offload_mode (LB5): controls whether
-- domain MCP tool results are kept inline ('off'), offloaded to S3 when they
-- exceed WHAGENT_TOOL_RESULT_OFFLOAD_BYTES ('threshold', the default), or
-- always offloaded to S3 ('always').
ALTER TABLE agent_definition
    ADD COLUMN tool_result_offload_mode TEXT NOT NULL DEFAULT 'threshold',
    ADD CONSTRAINT agent_definition_tool_result_offload_mode_check
        CHECK (tool_result_offload_mode IN ('off', 'threshold', 'always'));
