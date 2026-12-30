-- 029_context_records: immutable, linked context records plus their cold
-- archive index. context_archive is separate from transcript_archive so
-- context records are never mixed into sessions/{session_id}.jsonl.gz.
CREATE TABLE context_record (
    id               UUID PRIMARY KEY,
    session_id       UUID NOT NULL REFERENCES sessions (session_id),
    kind             TEXT NOT NULL,
    parent_head_id   UUID NULL REFERENCES context_record (id),
    explicit_ref_ids UUID[] NULL,
    payload          BYTEA NOT NULL,
    byte_size        BIGINT NOT NULL,
    sha256           TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT context_record_single_link_mode
        CHECK (parent_head_id IS NULL OR explicit_ref_ids IS NULL)
);

CREATE INDEX idx_context_record_session_created ON context_record (session_id, created_at, id);

CREATE TABLE context_archive (
    session_id     UUID PRIMARY KEY REFERENCES sessions (session_id),
    s3_bucket      TEXT NOT NULL,
    s3_key         TEXT NOT NULL,
    record_count   BIGINT NOT NULL,
    min_id         UUID NOT NULL,
    max_id         UUID NOT NULL,
    archived_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    hot_trimmed_at TIMESTAMPTZ NULL
);

CREATE INDEX idx_session_artifacts_session_event ON session_artifacts (session_id, event_id);
