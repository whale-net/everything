ALTER TABLE agent_definition
    DROP CONSTRAINT agent_definition_tool_result_offload_mode_check,
    DROP COLUMN tool_result_offload_mode;
