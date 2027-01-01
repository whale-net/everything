-- Per-definition opt-in: sessions started from this definition are readable
-- only by their on_behalf_of subject and the allowlisted client that started
-- them. Default false keeps the existing read-any-session rule.
ALTER TABLE agent_definition
    ADD COLUMN private_sessions BOOLEAN NOT NULL DEFAULT false;

-- Snapshot the opt-in on the session at start so later definition updates
-- never change an existing session's visibility (fails closed).
ALTER TABLE sessions
    ADD COLUMN private_sessions BOOLEAN NOT NULL DEFAULT false;
