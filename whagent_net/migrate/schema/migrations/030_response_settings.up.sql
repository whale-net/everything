-- Adds agent_definition.response_settings: optional response contract defaults
-- (schema and attempt limit) pinned per SCD2 revision. NULL preserves absence
-- for legacy rows.
ALTER TABLE agent_definition
    ADD COLUMN response_settings JSONB NULL,
    ADD CONSTRAINT agent_definition_response_settings_object_check
        CHECK (response_settings IS NULL OR jsonb_typeof(response_settings) = 'object'),
    ADD CONSTRAINT agent_definition_response_settings_attempt_limit_check
        CHECK (
            response_settings IS NULL
            OR NOT (response_settings ? 'attemptLimit')
            OR (
                jsonb_typeof(response_settings->'attemptLimit') = 'number'
                AND (response_settings->>'attemptLimit') ~ '^[0-9]+$'
                AND (response_settings->>'attemptLimit')::int BETWEEN 1 AND 10
            )
        );
