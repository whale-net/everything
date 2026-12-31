-- Region owners are left in place: they are current-value data that the
-- previous schema also accepted.
ALTER TABLE board_owner_history DROP COLUMN full_history;
