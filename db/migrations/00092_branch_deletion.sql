-- Deleting an archived branch for good deletes its row, and with it its conversation, its issue link and the Viewed
-- marks on it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Deleting
-- for good"). Its agents' tasks are the organization's record of what its agents did and spent, so they stay, naming
-- no branch any more, rather than going with it and taking their spend out of the organization's usage. A review
-- task names its branch while it works; one that ended may outlive it.
--
-- The audit log keeps the archived branch's row as it was, with whoever deleted it. Branches carry no trigger audit()
-- otherwise: pushes write them (00012). The trigger keeps the rows of archived branches only, the records that are
-- gone for good with them, deleted on their own or with their repository; a live branch's ref is in Git.

-- +goose Up

ALTER TABLE agent_tasks DROP CONSTRAINT agent_tasks_branch_id_fkey,
    ADD CONSTRAINT agent_tasks_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES branches (id) ON DELETE SET NULL;
ALTER TABLE agent_tasks DROP CONSTRAINT agent_tasks_review_head,
    ADD CONSTRAINT agent_tasks_review_head CHECK (kind <> 'review' OR (sha IS NOT NULL AND (branch_id IS NOT NULL OR ended_at IS NOT NULL)));
CREATE TRIGGER audit AFTER DELETE ON branches FOR EACH ROW WHEN (OLD.archived_at IS NOT NULL) EXECUTE FUNCTION audit();

-- +goose Down
DROP TRIGGER audit ON branches;
-- Rolling back deletes the review tasks whose branch was deleted for good, with their spend, as the cascade would
-- have; other tasks keep naming no branch.
DELETE FROM agent_tasks WHERE kind = 'review' AND branch_id IS NULL;
ALTER TABLE agent_tasks DROP CONSTRAINT agent_tasks_review_head,
    ADD CONSTRAINT agent_tasks_review_head CHECK (kind <> 'review' OR (sha IS NOT NULL AND branch_id IS NOT NULL));
ALTER TABLE agent_tasks DROP CONSTRAINT agent_tasks_branch_id_fkey,
    ADD CONSTRAINT agent_tasks_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES branches (id) ON DELETE CASCADE;
