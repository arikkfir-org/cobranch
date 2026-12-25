-- Importing issues: an issue brought in from elsewhere keeps its number, its creator, its dates and its comments' authors
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-import.mdx).
-- +goose Up

-- issues.import writes in other people's names, so of the built-in roles only Owner gets it. Appended, never set, so
-- other migrations' additions stay.
UPDATE roles SET permissions = permissions || '{issues.import}'
WHERE id = '00000000-0000-7000-8000-000000000201' AND NOT permissions @> '{issues.import}';

-- Importing an issue is issue.changed for webhooks, with action imported.
DROP TRIGGER queue_webhooks ON events;
CREATE TRIGGER queue_webhooks AFTER INSERT ON events FOR EACH ROW
    WHEN (NEW.org_id IS NOT NULL AND NEW.kind IN ('repo.pushed', 'review.submitted', 'chat.message.posted', 'chat.thread.started',
        'issue.created', 'issue.changed', 'issue.deleted', 'issue.branch_linked', 'issue.branch_unlinked',
        'issue.relation_added', 'issue.relation_removed', 'issue.imported'))
    EXECUTE FUNCTION queue_event_webhooks();

-- +goose Down
-- Rolling back keeps the imported issues, and takes issues.import from every role: one that holds nothing else is left
-- with no permission. The release before this one doesn't know an import, so the activity says the issue was created.
DROP TRIGGER queue_webhooks ON events;
CREATE TRIGGER queue_webhooks AFTER INSERT ON events FOR EACH ROW
    WHEN (NEW.org_id IS NOT NULL AND NEW.kind IN ('repo.pushed', 'review.submitted', 'chat.message.posted', 'chat.thread.started',
        'issue.created', 'issue.changed', 'issue.deleted', 'issue.branch_linked', 'issue.branch_unlinked',
        'issue.relation_added', 'issue.relation_removed'))
    EXECUTE FUNCTION queue_event_webhooks();
UPDATE events SET kind = 'issue.created' WHERE kind = 'issue.imported';
UPDATE roles SET permissions = array_remove(permissions, 'issues.import') WHERE permissions @> '{issues.import}';
