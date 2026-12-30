ALTER TABLE leaflab_api_token
    DROP CONSTRAINT leaflab_api_token_change_access_origin,
    DROP COLUMN change_access;
