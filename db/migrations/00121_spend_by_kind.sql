-- What a task's calls read, by kind: of the tokens a call read, those its provider read from its cache and those it
-- wrote there, which cost less, and more, than fresh input
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/model-catalog.md, "Pricing a call"). A call
-- recorded before has none of either.
-- +goose Up
ALTER TABLE task_spend
    ADD COLUMN cache_read_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    ADD COLUMN cache_write_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
    ADD CONSTRAINT task_spend_cache_tokens CHECK (cache_read_tokens + cache_write_tokens <= input_tokens);

-- +goose Down
ALTER TABLE task_spend DROP CONSTRAINT task_spend_cache_tokens, DROP COLUMN cache_write_tokens, DROP COLUMN cache_read_tokens;
