-- Migration 044: board grants and verified sign-in email.
-- A share is a grant from one board ownership period to a recipient user.
-- Ended shares are kept; nothing is backfilled, so after upgrade no board is
-- shared with anyone but its owner.

ALTER TABLE leaflab_user ADD COLUMN email_verified BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE board_share (
    board_share_id            BIGSERIAL   PRIMARY KEY,
    board_id                  BIGINT      NOT NULL REFERENCES board(board_id) ON DELETE CASCADE,
    recipient_leaflab_user_id BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    board_owner_history_id    BIGINT      NOT NULL REFERENCES board_owner_history(board_owner_history_id) ON DELETE CASCADE,
    valid_from                TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to                  TIMESTAMPTZ,
    created_by_leaflab_user_id BIGINT     NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    ended_by_leaflab_user_id  BIGINT      REFERENCES leaflab_user(leaflab_user_id)
);

CREATE INDEX idx_board_share_board_id ON board_share(board_id);
CREATE INDEX idx_board_share_recipient ON board_share(recipient_leaflab_user_id);
CREATE INDEX idx_board_share_ownership ON board_share(board_owner_history_id);

-- One open share per board and recipient. Ended rows are kept and a later
-- share is a new row.
CREATE UNIQUE INDEX idx_board_share_open
    ON board_share(board_id, recipient_leaflab_user_id)
    WHERE valid_to IS NULL;

-- Closing a board ownership period ends the board's open shares in the same
-- transaction. Ended shares are never reopened.
CREATE FUNCTION board_share_end_on_ownership_close() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE board_share
    SET valid_to = NEW.valid_to
    WHERE board_id = NEW.board_id
      AND valid_to IS NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_board_share_end_on_ownership_close
    AFTER UPDATE OF valid_to ON board_owner_history
    FOR EACH ROW
    WHEN (OLD.valid_to IS NULL AND NEW.valid_to IS NOT NULL)
    EXECUTE FUNCTION board_share_end_on_ownership_close();
