-- Migration 025: a board may register a replacement for its current device
-- credential. Only its hash is stored, on the current row, so closing that row
-- (promotion or re-enrolment) discards it.
ALTER TABLE device_credential ADD COLUMN pending_hash TEXT;
