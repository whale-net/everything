-- Migration 043: setup-agent change proposals. The agent proposes one exact
-- change; only the proposing user approves it in LeafLab, and one approval
-- applies that stored change once.

CREATE TABLE setup_change_proposal (
    setup_change_proposal_id BIGSERIAL   PRIMARY KEY,
    leaflab_user_id          BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id) ON DELETE CASCADE,
    board_id                 BIGINT      NOT NULL REFERENCES board(board_id) ON DELETE CASCADE,
    kind                     TEXT        NOT NULL,
    -- The exact change payload, frozen at creation; never edited afterwards.
    change_payload           JSONB       NOT NULL,
    -- The sensors the preview listed as retired; apply retires only these.
    retire_sensor_ids        BIGINT[]    NOT NULL DEFAULT '{}',
    state                    TEXT        NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'approved', 'declined', 'refused')),
    result                   TEXT        NOT NULL DEFAULT '',
    resulting_change_id      BIGINT      REFERENCES sensor_change(sensor_change_id) ON DELETE SET NULL,
    created_at               TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    decided_at               TIMESTAMPTZ,
    applied_at               TIMESTAMPTZ
);

CREATE INDEX idx_setup_change_proposal_user_board
    ON setup_change_proposal(leaflab_user_id, board_id, created_at DESC);
