-- Migration 023 down: remove inferred parent-history rows and the inferred column.
DELETE FROM region_parent_history WHERE inferred = TRUE;
ALTER TABLE region_parent_history DROP COLUMN inferred;
