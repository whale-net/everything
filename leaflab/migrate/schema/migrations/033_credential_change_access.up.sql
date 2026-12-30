-- Migration 033: change access on API tokens and agent credentials. A
-- credential is read-only unless its owner grants it in the web UI; only
-- tokens-page tokens and agent sign-ins can ever hold it.

ALTER TABLE leaflab_api_token
    ADD COLUMN change_access BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE leaflab_api_token
    ADD CONSTRAINT leaflab_api_token_change_access_origin
    CHECK (NOT change_access OR COALESCE(origin, '') IN ('sign_in', 'tokens_page'));
