-- Migration 048: append-only log of who changed a board and what changed.
-- One row per board write (rename, sensor add/rewire/rename/retire/unretire,
-- enable, poll interval, config push, board and sensor placement), kept so the
-- owner can see who made the change and undo it by hand. Rows are never
-- updated or deleted; there is no foreign key on the credential, so the record
-- survives the token or agent credential that made the change.

CREATE TABLE board_change_log (
    board_change_log_id BIGSERIAL   PRIMARY KEY,
    board_id            BIGINT      NOT NULL REFERENCES board(board_id) ON DELETE RESTRICT,
    changed_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    actor_user_id       BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id) ON DELETE RESTRICT,
    -- leaflab_api_token.id when an API token or agent made the change; NULL
    -- for a signed-in web user. No foreign key.
    actor_credential_id UUID,
    change_kind         TEXT        NOT NULL,
    -- The sensor the change is about, when it is about one; no foreign key so
    -- the row never blocks a sensor's removal.
    sensor_id           BIGINT,
    summary             TEXT        NOT NULL,
    -- Enough to reverse the change by hand; JSONB, NULL when not applicable.
    previous_value      JSONB,
    new_value           JSONB
);

CREATE INDEX idx_board_change_log_board
    ON board_change_log(board_id, changed_at DESC, board_change_log_id DESC);
CREATE INDEX idx_board_change_log_actor
    ON board_change_log(actor_user_id, board_change_log_id DESC);
CREATE INDEX idx_board_change_log_sensor
    ON board_change_log(sensor_id, board_change_log_id DESC)
    WHERE sensor_id IS NOT NULL;

-- board_change_log is append-only: no row is ever updated or deleted.
CREATE FUNCTION board_change_log_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% rows are append-only: % refused', TG_TABLE_NAME, TG_OP;
END;
$$;

CREATE TRIGGER trg_board_change_log_append_only
    BEFORE UPDATE OR DELETE ON board_change_log
    FOR EACH ROW
    EXECUTE FUNCTION board_change_log_append_only();
