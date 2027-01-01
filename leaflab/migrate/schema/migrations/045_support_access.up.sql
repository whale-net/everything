-- Migration 045: audited admin support access.
-- An admin's view-only support access to another user's content is recorded
-- as append-only rows. No row is ever updated or deleted, and no cascading
-- foreign key may remove one. No rows are backfilled, so after upgrade no
-- support access exists and no existing request changes behaviour.

CREATE TABLE support_access (
    support_access_id      BIGSERIAL   PRIMARY KEY,
    admin_leaflab_user_id  BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id) ON DELETE RESTRICT,
    target_leaflab_user_id BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id) ON DELETE RESTRICT,
    reason                 TEXT        NOT NULL CHECK (btrim(reason) <> ''),
    started_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at             TIMESTAMPTZ NOT NULL,
    CHECK (expires_at = started_at + INTERVAL '60 minutes')
);

CREATE INDEX idx_support_access_admin ON support_access(admin_leaflab_user_id);
CREATE INDEX idx_support_access_target ON support_access(target_leaflab_user_id);

-- The access always expires exactly 60 minutes after it starts.
CREATE FUNCTION support_access_set_expiry() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.expires_at := NEW.started_at + INTERVAL '60 minutes';
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_support_access_set_expiry
    BEFORE INSERT ON support_access
    FOR EACH ROW
    EXECUTE FUNCTION support_access_set_expiry();

-- One insert-only row records that an access was ended; the access row is
-- never updated.
CREATE TABLE support_access_end (
    support_access_end_id BIGSERIAL   PRIMARY KEY,
    support_access_id     BIGINT      NOT NULL UNIQUE REFERENCES support_access(support_access_id) ON DELETE RESTRICT,
    ended_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- One row per item viewed under an access. Repeated views of the same item
-- under the same access add nothing; the name kept is the name when viewed.
CREATE TABLE support_access_view (
    support_access_view_id BIGSERIAL   PRIMARY KEY,
    support_access_id      BIGINT      NOT NULL REFERENCES support_access(support_access_id) ON DELETE RESTRICT,
    view_kind              TEXT        NOT NULL CHECK (view_kind IN ('board', 'sensor', 'location')),
    item_id                BIGINT      NOT NULL,
    name                   TEXT        NOT NULL DEFAULT '',
    viewed_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (support_access_id, view_kind, item_id)
);

CREATE INDEX idx_support_access_view_access ON support_access_view(support_access_id);

-- The target user's last opening of their support trail.
CREATE TABLE support_trail_opened (
    target_leaflab_user_id BIGINT      PRIMARY KEY REFERENCES leaflab_user(leaflab_user_id) ON DELETE RESTRICT,
    opened_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- support_access, support_access_end and support_access_view are append-only.
CREATE FUNCTION support_access_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% rows are append-only: % refused', TG_TABLE_NAME, TG_OP;
END;
$$;

CREATE TRIGGER trg_support_access_append_only
    BEFORE UPDATE OR DELETE ON support_access
    FOR EACH ROW
    EXECUTE FUNCTION support_access_append_only();

CREATE TRIGGER trg_support_access_end_append_only
    BEFORE UPDATE OR DELETE ON support_access_end
    FOR EACH ROW
    EXECUTE FUNCTION support_access_append_only();

CREATE TRIGGER trg_support_access_view_append_only
    BEFORE UPDATE OR DELETE ON support_access_view
    FOR EACH ROW
    EXECUTE FUNCTION support_access_append_only();
