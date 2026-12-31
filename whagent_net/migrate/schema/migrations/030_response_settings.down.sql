ALTER TABLE agent_definition
    DROP CONSTRAINT agent_definition_response_settings_attempt_limit_check,
    DROP CONSTRAINT agent_definition_response_settings_object_check,
    DROP COLUMN response_settings;
