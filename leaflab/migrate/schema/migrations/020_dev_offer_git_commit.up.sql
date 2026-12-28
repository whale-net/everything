-- Migration 020: record the source commit of each dev build on its offer.
-- Nullable: production offers and dev offers queued before this migration
-- carry no commit.
ALTER TABLE firmware_offer ADD COLUMN git_commit TEXT;
