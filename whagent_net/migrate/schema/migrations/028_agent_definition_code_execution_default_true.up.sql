-- Enable sandboxed code execution (run_python) by default; agents must opt out explicitly.
ALTER TABLE agent_definition
    ALTER COLUMN code_execution SET DEFAULT true;

-- Supersede current rows that are still off via SCD2 close-and-open.
WITH closed AS (
    UPDATE agent_definition
    SET valid_to = NOW()
    WHERE valid_to IS NULL AND code_execution = false
    RETURNING *
)
INSERT INTO agent_definition (
    agent_id, scope, model, model_definition_id, tool_set,
    max_turns, max_cost_usd, max_tool_iterations, required_role,
    tool_loading_mode, tool_result_offload_mode, system_prompt,
    idle_timeout_seconds, web_search, web_search_max_searches,
    code_execution, valid_from
)
SELECT
    agent_id, scope, model, model_definition_id, tool_set,
    max_turns, max_cost_usd, max_tool_iterations, required_role,
    tool_loading_mode, tool_result_offload_mode, system_prompt,
    idle_timeout_seconds, web_search, web_search_max_searches,
    true, valid_to
FROM closed;
