-- Web searches per turn. incomplete marks a turn where a searching call
-- reported no count, so the number is a lower bound.
ALTER TABLE turn_usage
    ADD COLUMN web_search_requests BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN web_search_count_incomplete BOOLEAN NOT NULL DEFAULT false;
