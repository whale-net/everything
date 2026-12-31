-- Migration 040: ownership visibility.
-- full_history marks the one open ownership that keeps the board's entire
-- history: it was already open at upgrade, and the board had no earlier
-- ownership record of any user. Every ownership inserted after the upgrade
-- takes the FALSE default and sees only data from its own valid_from.
-- Application INSERTs do not set this column.

ALTER TABLE board_owner_history ADD COLUMN full_history BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE board_owner_history h
SET full_history = TRUE
WHERE h.valid_to IS NULL
  AND NOT EXISTS (
      SELECT 1
      FROM board_owner_history o
      WHERE o.board_id = h.board_id
        AND o.board_owner_history_id <> h.board_owner_history_id
  );

-- Locations without an owner go to the longest-standing admin (lowest
-- leaflab_user_id, as in migration 016). With no admin the subquery is NULL
-- and the locations stay unowned, which is not an error.
UPDATE region
SET owner_leaflab_user_id = (
    SELECT r.leaflab_user_id
    FROM leaflab_user_role r
    WHERE r.role = 'admin' AND r.valid_to IS NULL
    ORDER BY r.leaflab_user_id
    LIMIT 1
)
WHERE owner_leaflab_user_id IS NULL;
