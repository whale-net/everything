-- Migration 046: households, memberships and invitations.
-- A household is one open household row managed by its creator. Memberships
-- and invitations are SCD2 grants: the open row (valid_to IS NULL) is
-- current and ended rows are kept. Nothing is backfilled, so after upgrade
-- no household exists.

CREATE TABLE household (
    household_id               BIGSERIAL   PRIMARY KEY,
    created_by_leaflab_user_id BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    valid_from                 TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to                   TIMESTAMPTZ,
    ended_by_leaflab_user_id   BIGINT      REFERENCES leaflab_user(leaflab_user_id),
    CHECK ((valid_to IS NULL) = (ended_by_leaflab_user_id IS NULL))
);

CREATE TABLE household_membership (
    household_membership_id    BIGSERIAL   PRIMARY KEY,
    household_id               BIGINT      NOT NULL REFERENCES household(household_id),
    leaflab_user_id            BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    is_manager                 BOOLEAN     NOT NULL DEFAULT FALSE,
    valid_from                 TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to                   TIMESTAMPTZ,
    created_by_leaflab_user_id BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    ended_by_leaflab_user_id   BIGINT      REFERENCES leaflab_user(leaflab_user_id),
    CHECK ((valid_to IS NULL) = (ended_by_leaflab_user_id IS NULL))
);

-- At most one open membership per user: a user belongs to one household.
CREATE UNIQUE INDEX idx_household_membership_open_user
    ON household_membership(leaflab_user_id)
    WHERE valid_to IS NULL;

-- One open manager per household: the creator.
CREATE UNIQUE INDEX idx_household_membership_open_manager
    ON household_membership(household_id)
    WHERE valid_to IS NULL AND is_manager;

CREATE INDEX idx_household_membership_open_household
    ON household_membership(household_id)
    WHERE valid_to IS NULL;

CREATE TABLE household_invitation (
    household_invitation_id    BIGSERIAL   PRIMARY KEY,
    household_id               BIGINT      NOT NULL REFERENCES household(household_id),
    invitee_leaflab_user_id    BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    created_by_leaflab_user_id BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    valid_from                 TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to                   TIMESTAMPTZ,
    ended_by_leaflab_user_id   BIGINT      REFERENCES leaflab_user(leaflab_user_id),
    outcome                    TEXT        CHECK (outcome IN ('accepted', 'declined', 'cancelled', 'dissolved')),
    CHECK ((valid_to IS NULL) = (ended_by_leaflab_user_id IS NULL)),
    CHECK ((valid_to IS NULL) = (outcome IS NULL))
);

-- One open invitation per household and invitee; ended rows are kept and a
-- later invitation is a new row.
CREATE UNIQUE INDEX idx_household_invitation_open
    ON household_invitation(household_id, invitee_leaflab_user_id)
    WHERE valid_to IS NULL;

CREATE INDEX idx_household_invitation_open_invitee
    ON household_invitation(invitee_leaflab_user_id)
    WHERE valid_to IS NULL;
