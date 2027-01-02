-- Migration 047: household shares of a board or a location.
-- A household share is an SCD2 grant made by an item's owner to the owner's
-- household: a board grant bound to its current board_owner_history period
-- (like board_share) or a location grant naming the region the owner shares.
-- Ended rows are kept; nothing is backfilled, so after upgrade nothing is
-- shared with any household.

CREATE TABLE household_share (
    household_share_id         BIGSERIAL   PRIMARY KEY,
    household_id               BIGINT      NOT NULL REFERENCES household(household_id),
    board_id                   BIGINT      REFERENCES board(board_id) ON DELETE CASCADE,
    board_owner_history_id     BIGINT      REFERENCES board_owner_history(board_owner_history_id) ON DELETE CASCADE,
    region_id                  BIGINT      REFERENCES region(region_id) ON DELETE CASCADE,
    valid_from                 TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to                   TIMESTAMPTZ,
    created_by_leaflab_user_id BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    ended_by_leaflab_user_id   BIGINT      REFERENCES leaflab_user(leaflab_user_id),
    CHECK (
        (board_id IS NOT NULL AND board_owner_history_id IS NOT NULL AND region_id IS NULL)
        OR (board_id IS NULL AND board_owner_history_id IS NULL AND region_id IS NOT NULL)
    )
);

CREATE INDEX idx_household_share_household ON household_share(household_id);
CREATE INDEX idx_household_share_board ON household_share(board_id);
CREATE INDEX idx_household_share_ownership ON household_share(board_owner_history_id);
CREATE INDEX idx_household_share_region ON household_share(region_id);
CREATE INDEX idx_household_share_creator ON household_share(created_by_leaflab_user_id);

-- One open household share per item and household. Ended rows are kept and a
-- later share is a new row.
CREATE UNIQUE INDEX idx_household_share_open_board
    ON household_share(household_id, board_id)
    WHERE valid_to IS NULL AND board_id IS NOT NULL;

CREATE UNIQUE INDEX idx_household_share_open_region
    ON household_share(household_id, region_id)
    WHERE valid_to IS NULL AND region_id IS NOT NULL;

-- Closing a board ownership period ends the board's open household shares in
-- the same transaction, as it already ends its open board_share rows.
-- Rows ended by the system leave ended_by_leaflab_user_id NULL.
CREATE OR REPLACE FUNCTION board_share_end_on_ownership_close() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE board_share
    SET valid_to = NEW.valid_to
    WHERE board_id = NEW.board_id
      AND valid_to IS NULL;

    UPDATE household_share
    SET valid_to = NEW.valid_to
    WHERE board_id = NEW.board_id
      AND valid_to IS NULL;

    RETURN NEW;
END;
$$;

-- Dissolving a household ends every open household share of it in the same
-- transaction.
CREATE FUNCTION household_share_end_on_household_close() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE household_share
    SET valid_to = NEW.valid_to
    WHERE household_id = NEW.household_id
      AND valid_to IS NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_household_share_end_on_household_close
    AFTER UPDATE OF valid_to ON household
    FOR EACH ROW
    WHEN (OLD.valid_to IS NULL AND NEW.valid_to IS NOT NULL)
    EXECUTE FUNCTION household_share_end_on_household_close();

-- A member leaving or being removed ends the shares that member created on
-- their item in the same transaction, so they never revive on rejoin.
CREATE FUNCTION household_share_end_on_membership_close() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE household_share
    SET valid_to = NEW.valid_to
    WHERE household_id = NEW.household_id
      AND created_by_leaflab_user_id = NEW.leaflab_user_id
      AND valid_to IS NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_household_share_end_on_membership_close
    AFTER UPDATE OF valid_to ON household_membership
    FOR EACH ROW
    WHEN (OLD.valid_to IS NULL AND NEW.valid_to IS NOT NULL)
    EXECUTE FUNCTION household_share_end_on_membership_close();
