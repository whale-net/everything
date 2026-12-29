-- Migration 024 down: remove saved time zone column from leaflab_user.
ALTER TABLE leaflab_user
    DROP COLUMN time_zone;
