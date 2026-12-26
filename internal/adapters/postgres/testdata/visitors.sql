-- visitors_fixture writes, in repository repo of organization org, what a visitor of a public repository reads and
-- what they never do: a row of every table visitors read, numbered n so that repositories of one organization keep
-- their numbers apart, and beside them an API key, an artifact nobody made public, an issue of a private repository,
-- a link from a branch to that issue and a relation to it, an artifact closed on the repository's issue and one open on
-- the other, a private conversation about the repository, with their
-- chats and events, and an event of the organization's own activity.
CREATE FUNCTION visitors_fixture(org uuid, repo uuid, n int) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    sha text := md5(repo::text) || '00000000';
    job uuid := gen_random_uuid();
    target uuid := gen_random_uuid();
    push uuid := gen_random_uuid();
    branch uuid := gen_random_uuid();
    loose_branch uuid := gen_random_uuid();
    run uuid := gen_random_uuid();
    environment uuid := gen_random_uuid();
    issue uuid := gen_random_uuid();
    loose_issue uuid := gen_random_uuid();
    loose_repo uuid := gen_random_uuid();
    twin_issue uuid := gen_random_uuid();
    label uuid := gen_random_uuid();
    conversation uuid := gen_random_uuid();
    public_artifact uuid := gen_random_uuid();
    private_artifact uuid := gen_random_uuid();
    open_file uuid := gen_random_uuid();
    closed_file uuid := gen_random_uuid();
    loose_file uuid := gen_random_uuid();
    thread uuid;
    author uuid := (SELECT id FROM principals WHERE kind = 'user' ORDER BY id LIMIT 1);
BEGIN
    INSERT INTO principals (id, kind, display_name, org_id) VALUES
        (job, 'job', 'ci ' || n, org), (target, 'target', 'preview ' || n, org), (gen_random_uuid(), 'api_key', 'deploy ' || n, org);
    INSERT INTO pushes (id, org_id, repo_id, transport, ref_updates, received_at) VALUES (push, org, repo, 'https', '[]', now());
    INSERT INTO commits (repo_id, sha, org_id, tree, parents, message, author_name, author_email, authored_at, author_zone,
        committer_name, committer_email, committed_at, committer_zone, first_push_id)
    VALUES (repo, sha, org, sha, '{}', 'First', 'Ada', 'ada@example.com', now(), '+0000', 'Ada', 'ada@example.com', now(), '+0000', push);
    INSERT INTO refs (repo_id, name, org_id, sha) VALUES (repo, 'refs/heads/main', org, sha);
    INSERT INTO repository_icons (repo_id, org_id, sha, readme, icon, picked_by) VALUES (repo, org, sha, sha, 'rocket', 'deepseek/flash');
    INSERT INTO packs (repo_id, name, org_id, upload_id, size, object_count) VALUES (repo, 'pack-' || n, org, gen_random_uuid(), 1, 1);
    INSERT INTO settings_files (repo_id, blob, org_id, settings, error) VALUES (repo, sha, org, '{}', '');
    INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at) VALUES
        (branch, org, repo, 'main', sha, now(), now()), (loose_branch, org, repo, 'loose', sha, now(), now());
    INSERT INTO annotations (id, org_id, repo_id, sha, name, status) VALUES (gen_random_uuid(), org, repo, sha, 'lint', 'pending');
    INSERT INTO merge_requirements (repo_id, branch, org_id, annotations, linear_history) VALUES (repo, 'main', org, '{}', false);
    INSERT INTO reviews (id, org_id, repo_id, sha, state) VALUES (gen_random_uuid(), org, repo, sha, 'approved');
    INSERT INTO jobs (principal_id, org_id, repo_id, name) VALUES (job, org, repo, 'ci');
    INSERT INTO job_runs (id, org_id, repo_id, number, job_id, sha, ref, trigger, definition, state)
    VALUES (run, org, repo, 1, job, sha, 'refs/heads/main', '{}', '{}', 'queued');
    INSERT INTO job_run_steps (run_id, position, name, state) VALUES (run, 0, 'test', 'waiting');
    -- A run that ended, which its job's day of performance_days counts.
    INSERT INTO job_runs (id, org_id, repo_id, number, job_id, sha, ref, trigger, definition, state, ended_at)
    VALUES (gen_random_uuid(), org, repo, 2, job, sha, 'refs/heads/main', '{}', '{}', 'succeeded', now());
    INSERT INTO run_artifacts (run_id, name, size_bytes, kept) VALUES (run, 'image', 3, true);
    INSERT INTO delivery_targets (principal_id, org_id, repo_id, name) VALUES (target, org, repo, 'preview');
    INSERT INTO environments (id, org_id, repo_id, target_id, branch, namespace, service_account)
    VALUES (environment, org, repo, target, 'main', 'preview-' || n, 'website');
    INSERT INTO environment_objects (environment_id, position, api_group, version, kind, namespace, name, uid)
    VALUES (environment, 0, '', 'v1', 'ConfigMap', 'preview-' || n, 'site', gen_random_uuid()::text);
    INSERT INTO deliveries (id, org_id, repo_id, number, environment_id, kind, sha, trigger, state)
    VALUES (gen_random_uuid(), org, repo, 1, environment, 'deliver', sha, 'push', 'queued');
    INSERT INTO labels (id, org_id, name) VALUES (label, org, 'bug ' || n);
    INSERT INTO repositories (id, org_id, slug, name) VALUES (loose_repo, org, 'loose-' || n, 'Loose');
    INSERT INTO issues (id, org_id, number, title, repo_id, created_by) VALUES
        (issue, org, 1000 + 2 * n, 'Broken', repo, author), (loose_issue, org, 1001 + 2 * n, 'Somewhere', loose_repo, author),
        (twin_issue, org, 5000 + n, 'Broken again', repo, author);
    INSERT INTO issue_relations (from_issue_id, to_issue_id, org_id, kind) VALUES (issue, twin_issue, org, 'related'), (issue, loose_issue, org, 'blocks');
    INSERT INTO epic_orders (epic_id, org_id, issue_ids) VALUES (issue, org, ARRAY[twin_issue]), (loose_issue, org, ARRAY[twin_issue]);
    INSERT INTO issue_labels (issue_id, label_id) VALUES (issue, label), (loose_issue, label);
    INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, issue_key)
    SELECT l.branch_id, org, l.issue_id, l.link_origin, o.issue_key
    FROM (VALUES (branch, issue, 'name'), (loose_branch, loose_issue, 'hand')) l (branch_id, issue_id, link_origin), organizations o
    WHERE o.id = org;
    INSERT INTO chat_threads (id, org_id, repo_id, branch_id) VALUES (gen_random_uuid(), org, repo, branch) RETURNING id INTO thread;
    INSERT INTO chat_messages (id, thread_id, org_id, author_id, body) VALUES (gen_random_uuid(), thread, org, author, 'On the branch');
    INSERT INTO chat_threads (id, org_id, issue_id) VALUES (gen_random_uuid(), org, issue) RETURNING id INTO thread;
    INSERT INTO chat_messages (id, thread_id, org_id, author_id, body) VALUES (gen_random_uuid(), thread, org, author, 'On the issue');
    INSERT INTO chat_threads (id, org_id, issue_id) VALUES (gen_random_uuid(), org, loose_issue) RETURNING id INTO thread;
    INSERT INTO chat_messages (id, thread_id, org_id, author_id, body) VALUES (gen_random_uuid(), thread, org, author, 'On the private repository');
    INSERT INTO conversations (id, org_id, owner_id, repo_id) VALUES (conversation, org, author, repo);
    INSERT INTO chat_threads (id, org_id, conversation_id) VALUES (gen_random_uuid(), org, conversation) RETURNING id INTO thread;
    INSERT INTO chat_messages (id, thread_id, org_id, author_id, body) VALUES (gen_random_uuid(), thread, org, author, 'Between us');
    INSERT INTO events (actor_id, org_id, kind, subject_id) VALUES
        (author, org, 'issue.created', issue), (author, org, 'chat.message', issue), (author, org, 'chat.message', branch),
        (author, org, 'issue.created', loose_issue), (author, org, 'chat.message', loose_issue),
        (author, org, 'chat.message', conversation), (author, org, 'repository.created', repo);
    INSERT INTO artifacts (id, org_id, repo_id, title, kind, public_access) VALUES
        (public_artifact, org, repo, 'Plan', 'document', 'view'), (private_artifact, org, repo, 'Notes', 'document', 'none'),
        (open_file, org, NULL, 'Open', 'document', 'none'), (closed_file, org, NULL, 'Closed', 'document', 'none'),
        (loose_file, org, NULL, 'Loose', 'document', 'none');
    INSERT INTO artifact_versions (artifact_id, number, id, media_type, body) VALUES
        (public_artifact, 1, gen_random_uuid(), 'text/markdown', '# Plan'), (private_artifact, 1, gen_random_uuid(), 'text/markdown', '# Notes'),
        (open_file, 1, gen_random_uuid(), 'text/markdown', '# Open'), (closed_file, 1, gen_random_uuid(), 'text/markdown', '# Closed'),
        (loose_file, 1, gen_random_uuid(), 'text/markdown', '# Loose');
    -- One marked public is on the issue closed, which its public audience opens all the same.
    INSERT INTO issue_artifacts (issue_id, artifact_id, org_id, open_to_readers) VALUES
        (issue, open_file, org, true), (issue, closed_file, org, false), (issue, public_artifact, org, false),
        (loose_issue, loose_file, org, true), (loose_issue, open_file, org, false);
    INSERT INTO events (actor_id, org_id, kind, subject_id, details)
    SELECT author, org, 'issue.artifact_added', ia.issue_id, jsonb_build_object('artifactID', ia.artifact_id)
    FROM issue_artifacts ia WHERE ia.issue_id IN (issue, loose_issue);
END
$$;
