-- 025_session_artifacts: metadata index for session-scoped S3 artifacts
-- (large offloaded tool results and generated files). Blob bodies live in S3
-- under sessions/{session_id}/artifacts/{artifact_id}, coexisting with the
-- cold transcript archive at sessions/{session_id}.jsonl.gz.
CREATE TABLE session_artifacts (
    id           UUID PRIMARY KEY,
    session_id   UUID NOT NULL REFERENCES sessions (session_id),
    event_id     UUID NULL REFERENCES transcript_event (event_id),
    virtual_path TEXT NOT NULL,
    s3_bucket    TEXT NOT NULL,
    s3_key       TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size_bytes   BIGINT NOT NULL,
    sha256       TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_session_artifacts_session_created ON session_artifacts (session_id, created_at, id);
