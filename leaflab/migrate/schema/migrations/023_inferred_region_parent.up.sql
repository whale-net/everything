-- Migration 023: infer pre-history region parents from creation timestamps.
--
-- Migration 017 backfilled region_parent_history with valid_from = NOW(),
-- leaving pre-existing nested regions without parent history before that
-- instant. For each region whose earliest history row records a non-NULL
-- parent, insert a closed inferred row covering
-- [GREATEST(child.created_at, parent.created_at), first.valid_from) when
-- that interval is non-empty. Existing rows are left unchanged so each region
-- keeps exactly one open row.

ALTER TABLE region_parent_history
    ADD COLUMN inferred BOOLEAN NOT NULL DEFAULT FALSE;

WITH first_row AS (
    SELECT DISTINCT ON (region_id)
        region_id,
        parent_region_id,
        valid_from
    FROM region_parent_history
    ORDER BY region_id, valid_from, history_id
)
INSERT INTO region_parent_history (region_id, parent_region_id, valid_from, valid_to, inferred)
SELECT
    f.region_id,
    f.parent_region_id,
    GREATEST(child.created_at, parent.created_at),
    f.valid_from,
    TRUE
FROM first_row f
JOIN region child  ON child.region_id  = f.region_id
JOIN region parent ON parent.region_id = f.parent_region_id
WHERE f.parent_region_id IS NOT NULL
  AND GREATEST(child.created_at, parent.created_at) < f.valid_from;
