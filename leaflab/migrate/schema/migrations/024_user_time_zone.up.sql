-- Migration 024: add optional saved IANA time zone to leaflab_user.
ALTER TABLE leaflab_user
    ADD COLUMN time_zone TEXT NULL;
