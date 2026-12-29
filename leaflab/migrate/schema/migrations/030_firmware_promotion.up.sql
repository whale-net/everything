-- Migration 030: LeafLab's copy of this environment's firmware promotion
-- history, read from App Registry and replaced wholesale on every sync. Empty
-- until the first successful read, so nothing is offered before then.

CREATE TABLE IF NOT EXISTS firmware_promotion (
    registry_promotion_id TEXT        PRIMARY KEY,
    registry_artifact_id  TEXT        NOT NULL,
    build_number          BIGINT      NOT NULL,
    valid_from            TIMESTAMPTZ NOT NULL,
    valid_to              TIMESTAMPTZ
);

-- Releases boards without dev updates may see, approve and be offered: ever
-- promoted here, and no newer than the build promoted now.
CREATE OR REPLACE VIEW firmware_promoted_release AS
SELECT r.firmware_release_id
FROM firmware_release r
WHERE r.registry_artifact_id IN (SELECT registry_artifact_id FROM firmware_promotion)
  AND r.build_number <= (
      SELECT build_number FROM firmware_promotion
      ORDER BY (valid_to IS NULL) DESC, valid_from DESC, registry_promotion_id DESC
      LIMIT 1);
