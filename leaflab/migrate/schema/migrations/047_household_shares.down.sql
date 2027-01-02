DROP TRIGGER trg_household_share_end_on_membership_close ON household_membership;
DROP FUNCTION household_share_end_on_membership_close();
DROP TRIGGER trg_household_share_end_on_household_close ON household;
DROP FUNCTION household_share_end_on_household_close();
DROP TABLE household_share;

-- Restore the 044 ownership-close trigger function (board_share only).
CREATE OR REPLACE FUNCTION board_share_end_on_ownership_close() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE board_share
    SET valid_to = NEW.valid_to
    WHERE board_id = NEW.board_id
      AND valid_to IS NULL;
    RETURN NEW;
END;
$$;
