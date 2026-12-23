-- Automatic archiving: Cobranch archives a repository's branches by the policy its default branch's /cobranch.yaml
-- sets (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "The policy"), so
-- a branch may be archived for being merged or for being left idle, and by Cobranch itself.
-- +goose Up

-- Cobranch, the installation, as the principal of what it does by itself: it pushes the archiving of a branch its
-- policy names, so the push, its events and the archived branch say who, as those of a person do. It holds no grant
-- and no credential, so nobody signs in or acts as it.
INSERT INTO principals (id, kind, display_name) VALUES ('00000000-0000-7000-8000-000000000002', 'installation', 'Cobranch')
ON CONFLICT (id) DO NOTHING;

-- Why a branch was archived: besides a request and a client's push, the policy's merged (it merged at its head) and
-- inactive (nobody pushed, wrote in its conversation or reviewed its head for long enough).
ALTER TABLE branches DROP CONSTRAINT branches_archive_cause_check;
ALTER TABLE branches ADD CONSTRAINT branches_archive_cause_check
    CHECK (archive_cause IN ('request', 'push', 'merged', 'inactive'));

-- +goose Down
-- Rolling back reads the branches the policy archived as requested. Cobranch's principal stays once events name it, so
-- they and those branches keep saying who archived them, and the Up then keeps it.
UPDATE branches SET archive_cause = 'request' WHERE archive_cause IN ('merged', 'inactive');
ALTER TABLE branches DROP CONSTRAINT branches_archive_cause_check;
ALTER TABLE branches ADD CONSTRAINT branches_archive_cause_check CHECK (archive_cause IN ('request', 'push'));
DELETE FROM principals p WHERE p.id = '00000000-0000-7000-8000-000000000002'
    AND NOT EXISTS (SELECT 1 FROM events e WHERE e.actor_id = p.id);
