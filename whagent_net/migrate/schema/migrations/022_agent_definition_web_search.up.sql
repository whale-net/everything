-- Per-definition web search. Off for every existing and unspecified row.
-- agent_definition is SCD2 (017), so a change lands as a new version row.
ALTER TABLE agent_definition
    ADD COLUMN web_search BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN web_search_max_searches INT NOT NULL DEFAULT 1
        CONSTRAINT agent_definition_web_search_max_searches_check CHECK (web_search_max_searches BETWEEN 1 AND 5);
