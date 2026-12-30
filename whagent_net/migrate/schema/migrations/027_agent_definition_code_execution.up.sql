-- Per-definition sandboxed code execution gate (run_python). Off for every existing and unspecified row.
-- agent_definition is SCD2 (017), so a change lands as a new version row.
ALTER TABLE agent_definition
    ADD COLUMN code_execution BOOLEAN NOT NULL DEFAULT false;
