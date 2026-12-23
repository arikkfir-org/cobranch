-- Live transcripts: each entry recorded in a task's transcript notifies channel cobranch_changes (00066) with its
-- task's ID, as its transaction commits. A task's transcript stream then reads the new entries at once, and sends them
-- to the task's page and to the run page of an agent's run
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/live-logs.mdx, "Agents' runs"). Entries
-- carry no organization, so they name their task. Nobody changes an entry, and entries go only with their task, whose
-- own row notifies. So only a new entry notifies.

-- +goose Up

CREATE TRIGGER notify_changes AFTER INSERT ON agent_task_entries
    FOR EACH ROW EXECUTE FUNCTION notify_changes('task_id');

-- +goose Down

DROP TRIGGER notify_changes ON agent_task_entries;
