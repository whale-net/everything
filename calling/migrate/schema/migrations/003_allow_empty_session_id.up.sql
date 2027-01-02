-- An admitted test call may have no whagent-net session id yet; the dialling
-- step sets it once. Once the dial is claimed the id must be non-empty.
-- The column stays NOT NULL: empty means ''.
ALTER TABLE test_call
    ADD CONSTRAINT test_call_session_id_before_dial
    CHECK (dial_claimed_at IS NULL OR whagent_net_session_id <> '');
