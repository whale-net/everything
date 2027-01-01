DROP TRIGGER IF EXISTS trg_board_share_end_on_ownership_close ON board_owner_history;
DROP FUNCTION IF EXISTS board_share_end_on_ownership_close();
DROP TABLE board_share;
ALTER TABLE leaflab_user DROP COLUMN email_verified;
