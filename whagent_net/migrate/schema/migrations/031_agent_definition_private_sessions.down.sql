ALTER TABLE sessions
    DROP COLUMN private_sessions;

ALTER TABLE agent_definition
    DROP COLUMN private_sessions;
