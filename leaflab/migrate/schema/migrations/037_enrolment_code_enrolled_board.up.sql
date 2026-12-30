-- Migration 037: which board used an enrolment or re-pair code. NULL until
-- used, and for codes used before this migration.
ALTER TABLE enrolment_code
    ADD COLUMN enrolled_board_id BIGINT REFERENCES board(board_id);
