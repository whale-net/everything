-- Migration 028: record how each leaflab_api_token row was created
-- (sign_in, named, self_serve) via libs/go/auth StoreConfig.OriginColumn.
-- Existing rows stay NULL and are refused by origin-checked verification.

ALTER TABLE leaflab_api_token
    ADD COLUMN origin TEXT;
