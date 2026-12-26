package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/publication"
)

// TestPublicationStoreOrganizationChecks checks that an organization's checks of its own content are kept apart from
// its repositories', one unfinished at a time, that they read what the organization says of itself, and that their
// findings name it.
func TestPublicationStoreOrganizationChecks(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	own, created, err := f.checks.Create(ctx, f.olivia, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID,
		Sources: publication.OrganizationSources})
	if err != nil || !created || own.RepoID != uuid.Nil {
		t.Fatalf("Create() of the organization's = %+v, %t, %v; want a new check of its own content", own, created, err)
	}
	if again, created, err := f.checks.Create(ctx, f.max, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID}); err != nil || created ||
		again.ID != own.ID {
		t.Errorf("Create() while the organization's is unfinished = %+v, %t, %v; want %s", again, created, err, own.ID)
	}
	website := f.start(t)
	if _, _, err := f.checks.Create(ctx, f.olivia, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: uuid.New()}); !errors.Is(err, publication.ErrNotFound) {
		t.Errorf("Create() of an organization that isn't there = %v, want %v", err, publication.ErrNotFound)
	}
	for _, tc := range []struct {
		repoID uuid.UUID
		want   uuid.UUID
	}{{uuid.Nil, own.ID}, {f.website.ID, website.ID}} {
		listed, err := f.checks.List(ctx, f.acme.ID, tc.repoID, publication.Cursor{}, 10)
		if err != nil || len(listed) != 1 || listed[0].ID != tc.want {
			t.Errorf("List(%s) = %+v, %v; want %s alone", tc.repoID, listed, err, tc.want)
		}
	}
	var rows []publication.Row
	err = f.checks.Walk(ctx, f.acme.ID, uuid.Nil, publication.OrganizationSources, func(r publication.Row) error {
		rows = append(rows, r)
		return nil
	})
	if err != nil || len(rows) != 1 || rows[0].Kind != publication.ObjectOrganization || rows[0].ID != f.acme.ID ||
		fmt.Sprint(rows[0].Fields) != fmt.Sprint(fields("slug", f.acme.Slug, "name", f.acme.Name)) {
		t.Errorf("Walk() of the organization's = %+v, %v; want its slug and name", rows, err)
	}
	claimed := f.claim(t, own.ID)
	f.finish(t, claimed, publication.Finding{ID: uuid.Must(uuid.NewV7()), CheckID: own.ID, Kind: publication.KindSecret, SecretID: f.token.ID,
		SecretName: "token", Object: publication.ObjectOrganization, ObjectID: f.acme.ID, Field: "name", Line: 1, OccurrenceCount: 1})
	if found, err := f.checks.Findings(ctx, own.ID); err != nil || len(found) != 1 || found[0].Object != publication.ObjectOrganization ||
		found[0].ObjectID != f.acme.ID {
		t.Errorf("Findings() = %+v, %v; want the organization's name", found, err)
	}
}

// publicationChange is a change TestPublicationChecksGoStale makes after a check, and whether it makes the check stale.
type publicationChange struct {
	name      string
	org       bool // the change is made after a check of the organization's own content, not of website
	statement string
	change    func(t *testing.T, f *jobsFixture)
	wantStale bool
}

// publicationChanges are TestPublicationChecksGoStale's changes, in order, where $1 is website, $2 Acme and $3 Olivia.
func publicationChanges() []publicationChange {
	return []publicationChange{
		{name: "a branch moves", statement: "UPDATE refs SET sha = '" + shaA + "' WHERE repo_id = $1 AND name = 'refs/heads/ci'", wantStale: true},
		{name: "a branch written as it was", statement: "UPDATE refs SET sha = sha WHERE repo_id = $1"},
		{name: "the repository's description", statement: "UPDATE repositories SET description = 'Changed' WHERE id = $1", wantStale: true},
		{name: "an annotation's summary", statement: "UPDATE annotations SET summary = 'Changed' WHERE repo_id = $1", wantStale: true},
		{name: "a run's lease", statement: "UPDATE job_runs SET lease_until = now() WHERE repo_id = $1"},
		{name: "a run that ends", statement: "UPDATE job_runs SET ended_at = clock_timestamp() WHERE repo_id = $1", wantStale: true},
		{name: "a step's reason", statement: "UPDATE job_run_steps SET reason = 'Changed' WHERE run_id IN (SELECT id FROM job_runs WHERE repo_id = $1)",
			wantStale: true},
		{name: "an issue's title", statement: "UPDATE issues SET title = 'Changed' WHERE repo_id = $1", wantStale: true},
		{name: "another repository's issue", statement: "UPDATE issues SET title = 'Changed' WHERE repo_id <> $1"},
		{name: "an issue's activity", statement: `INSERT INTO events (actor_id, kind, subject_id, org_id)
			SELECT $3, 'issue.updated', id, $2 FROM issues WHERE repo_id = $1`, wantStale: true},
		{name: "another subject's activity", statement: "INSERT INTO events (actor_id, kind, subject_id, org_id) VALUES ($3, 'repository.updated', $1, $2)"},
		{name: "a label no issue bears", statement: "UPDATE labels SET description = 'Changed' WHERE org_id = $2 AND name = 'unused'"},
		{name: "an issue labelled", statement: `INSERT INTO issue_labels (issue_id, label_id)
			SELECT i.id, l.id FROM issues i, labels l WHERE i.repo_id = $1 AND l.org_id = $2 AND l.name = 'unused'`, wantStale: true},
		{name: "a label an issue bears", statement: "UPDATE labels SET description = 'Changed' WHERE org_id = $2 AND name = 'leak'", wantStale: true},
		{name: "an issue's comment", statement: `INSERT INTO chat_messages (id, thread_id, org_id, author_id, body)
			SELECT uuidv7(), t.id, $2, $3, 'Changed' FROM chat_threads t JOIN issues i ON i.id = t.issue_id WHERE i.repo_id = $1`, wantStale: true},
		{name: "a branch chat's message", statement: "UPDATE chat_messages SET body = 'Changed' WHERE body = 'thread-secret'", wantStale: true},
		{name: "a review, as its store writes it", change: func(t *testing.T, f *jobsFixture) {
			t.Helper()
			if _, err := f.c.SubmitReview(context.Background(), f.olivia, f.website.ID, shaB, code.ReviewInput{State: code.ReviewNeutral, Body: "Changed"}); err != nil {
				t.Fatal(err)
			}
		}, wantStale: true},
		{name: "a delivery's reason", statement: "UPDATE deliveries SET reason = 'Changed' WHERE repo_id = $1", wantStale: true},
		{name: "an environment's health", statement: "UPDATE environments SET health = 'degraded' WHERE repo_id = $1"},
		{name: "an environment's revision", statement: "UPDATE environments SET revision = 'Changed' WHERE repo_id = $1", wantStale: true},
		{name: "an object's health", statement: "UPDATE environment_objects SET health = 'degraded' WHERE environment_id IN (SELECT id FROM environments WHERE repo_id = $1)"},
		{name: "an object's message", statement: "UPDATE environment_objects SET message = 'Changed' WHERE environment_id IN (SELECT id FROM environments WHERE repo_id = $1)",
			wantStale: true},
		{name: "an archived branch renamed", statement: "UPDATE branches SET name = 'archived-renamed' WHERE repo_id = $1 AND archived_at IS NOT NULL", wantStale: true},
		{name: "an archived branch restored", statement: "UPDATE branches SET archived_at = NULL, archive_cause = NULL WHERE repo_id = $1 AND name = 'archived-renamed'",
			wantStale: true},
		{name: "a branch archived", statement: "UPDATE branches SET archived_at = now(), archive_cause = 'request' WHERE repo_id = $1 AND name = 'archived-renamed'",
			wantStale: true},
		{name: "the organization's name, for a repository's check", statement: "UPDATE organizations SET name = 'Acme Changed' WHERE id = $2"},
		{name: "the organization's name", org: true, statement: "UPDATE organizations SET name = 'Acme Again' WHERE id = $2", wantStale: true},
		{name: "a repository's description, for the organization's check", org: true, statement: "UPDATE repositories SET description = 'Again' WHERE id = $1"},
	}
}

// publicationArtifactChanges are publicationChanges' of artifacts, marked public or on an issue.
func publicationArtifactChanges() []publicationChange {
	return []publicationChange{
		{name: "an artifact marked public's summary", statement: "UPDATE artifacts SET summary = 'Changed' WHERE repo_id = $1 AND public_access = 'view'",
			wantStale: true},
		{name: "a version of an artifact marked public", statement: `INSERT INTO artifact_versions (artifact_id, number, id, media_type, body)
			SELECT id, (SELECT max(v.number) + 1 FROM artifact_versions v WHERE v.artifact_id = artifacts.id), uuidv7(), 'text/markdown', 'Changed' FROM artifacts WHERE repo_id = $1 AND public_access = 'view'`, wantStale: true},
		{name: "an artifact nobody marked public", statement: "UPDATE artifacts SET summary = 'Changed' WHERE repo_id = $1 AND public_access = 'none'"},
		{name: "a version of an artifact nobody marked public", statement: `INSERT INTO artifact_versions (artifact_id, number, id, media_type, body)
			SELECT id, (SELECT max(v.number) + 1 FROM artifact_versions v WHERE v.artifact_id = artifacts.id), uuidv7(), 'text/markdown', 'Changed' FROM artifacts WHERE repo_id = $1 AND public_access = 'none'`},
		{name: "an artifact marked public", statement: "UPDATE artifacts SET public_access = 'view' WHERE repo_id = $1 AND public_access = 'none'",
			wantStale: true},
		{name: "an artifact no longer marked public", statement: "UPDATE artifacts SET public_access = 'none' WHERE repo_id = $1 AND title = 'Draft'",
			wantStale: true},
		{name: "an artifact marked public, moved out", statement: "UPDATE artifacts SET repo_id = (SELECT id FROM repositories WHERE org_id = $2 AND id <> $1 ORDER BY id LIMIT 1) WHERE repo_id = $1 AND public_access = 'view'",
			wantStale: true},
		{name: "an artifact marked public, moved in", statement: "UPDATE artifacts SET repo_id = $1 WHERE org_id = $2 AND title = 'Release notes'", wantStale: true},
		{name: "an artifact open on an issue", statement: "UPDATE artifacts SET summary = 'Changed' WHERE title = 'Open on the issue'", wantStale: true},
		{name: "an artifact open on an issue, shared", statement: "UPDATE artifacts SET organization_access = 'view' WHERE title = 'Open on the issue'"},
		{name: "a version of an artifact open on an issue", statement: `INSERT INTO artifact_versions (artifact_id, number, id, media_type, body)
			SELECT id, 2, uuidv7(), 'text/markdown', 'Changed' FROM artifacts WHERE title = 'Open on the issue'`, wantStale: true},
		{name: "an artifact closed on an issue", statement: "UPDATE artifacts SET summary = 'Changed' WHERE title = 'Closed on the issue'"},
		{name: "an artifact opened on an issue", statement: `UPDATE issue_artifacts SET open_to_readers = true
			WHERE artifact_id = (SELECT id FROM artifacts WHERE title = 'Closed on the issue')`, wantStale: true},
		{name: "an artifact open on an issue, closed", statement: `UPDATE issue_artifacts SET open_to_readers = false
			WHERE artifact_id = (SELECT id FROM artifacts WHERE title = 'Closed on the issue')`, wantStale: true},
	}
}

// putOnIssue puts the artifact titled Closed on the issue on the repository's first issue, open to its readers or not.
func putOnIssue(openToReaders string) string {
	return `INSERT INTO issue_artifacts (issue_id, artifact_id, org_id, open_to_readers)
		SELECT (SELECT id FROM issues WHERE repo_id = $1 ORDER BY id LIMIT 1), id, org_id, ` + openToReaders + ` FROM artifacts WHERE title = 'Closed on the issue'`
}

// publicationDeletions are the deletions, and the stored secrets' changes, that make a check stale or don't, in order:
// each deletes what the next ones no longer read.
func publicationDeletions() []publicationChange {
	return []publicationChange{
		{name: "a branch deleted", statement: "DELETE FROM refs WHERE repo_id = $1 AND name = 'refs/heads/ci'", wantStale: true},
		{name: "an annotation deleted", statement: "DELETE FROM annotations WHERE repo_id = $1", wantStale: true},
		{name: "a step deleted", statement: "DELETE FROM job_run_steps WHERE run_id IN (SELECT id FROM job_runs WHERE repo_id = $1)", wantStale: true},
		{name: "a label taken off an issue", statement: "DELETE FROM issue_labels WHERE label_id IN (SELECT id FROM labels WHERE org_id = $2 AND name = 'unused')",
			wantStale: true},
		{name: "a label no issue bears, deleted", statement: "DELETE FROM labels WHERE org_id = $2 AND name = 'unused'"},
		{name: "a label an issue bears, deleted", statement: "DELETE FROM labels WHERE org_id = $2 AND name = 'leak'", wantStale: true},
		{name: "an issue's comment deleted, as its store deletes one", statement: `UPDATE chat_messages SET deleted_at = now(), body = ''
			WHERE deleted_at IS NULL AND thread_id IN (SELECT t.id FROM chat_threads t JOIN issues i ON i.id = t.issue_id WHERE i.repo_id = $1)`, wantStale: true},
		{name: "a branch chat deleted with its messages", statement: "DELETE FROM chat_threads WHERE repo_id = $1", wantStale: true},
		{name: "a review deleted", statement: "DELETE FROM reviews WHERE repo_id = $1", wantStale: true},
		{name: "an object deleted", statement: "DELETE FROM environment_objects WHERE environment_id IN (SELECT id FROM environments WHERE repo_id = $1)",
			wantStale: true},
		{name: "an environment deleted, as its store deletes one", statement: "UPDATE environments SET deleted_at = now() WHERE repo_id = $1 AND deleted_at IS NULL",
			wantStale: true},
		{name: "an artifact closed on an issue, taken off", statement: `DELETE FROM issue_artifacts
			WHERE artifact_id = (SELECT id FROM artifacts WHERE title = 'Closed on the issue')`},
		{name: "an artifact put closed on an issue", statement: putOnIssue("false")},
		{name: "an artifact taken off and put open on an issue", statement: `DELETE FROM issue_artifacts
			WHERE artifact_id = (SELECT id FROM artifacts WHERE title = 'Closed on the issue'); ` + putOnIssue("true"), wantStale: true},
		{name: "an artifact open on an issue, taken off", statement: `DELETE FROM issue_artifacts
			WHERE artifact_id = (SELECT id FROM artifacts WHERE title = 'Closed on the issue')`, wantStale: true},
		{name: "an artifact open on an issue, deleted", statement: "DELETE FROM artifacts WHERE title = 'Open on the issue'", wantStale: true},
		{name: "an issue deleted", statement: "DELETE FROM issues WHERE repo_id = $1", wantStale: true},
		{name: "an issue moved in", statement: "UPDATE issues SET repo_id = $1 WHERE org_id = $2 AND repo_id <> $1", wantStale: true},
		{name: "an issue moved out", statement: "UPDATE issues SET repo_id = (SELECT id FROM repositories WHERE org_id = $2 AND id <> $1 ORDER BY id LIMIT 1) WHERE repo_id = $1",
			wantStale: true},
		{name: "a live branch's head", statement: "UPDATE branches SET head = head WHERE repo_id = $1 AND archived_at IS NULL"},
		{name: "an archived branch deleted for good", statement: "DELETE FROM branches WHERE repo_id = $1 AND archived_at IS NOT NULL", wantStale: true},
		{name: "an artifact marked public, deleted", statement: "DELETE FROM artifacts WHERE repo_id = $1 AND public_access = 'view'", wantStale: true},
		{name: "a secret stored", statement: `INSERT INTO secrets (id, org_id, name, sealed_value) VALUES (uuidv7(), $2, 'publication-token', '\x01')`, wantStale: true},
		{name: "a secret renamed", statement: "UPDATE secrets SET name = 'publication-key' WHERE org_id = $2 AND name = 'publication-token'"},
		{name: "a secret given another value", statement: `UPDATE secrets SET sealed_value = '\x02' WHERE org_id = $2 AND name = 'publication-key'`, wantStale: true},
		{name: "a secret given another value, for the organization's check", org: true,
			statement: `UPDATE secrets SET sealed_value = '\x03' WHERE org_id = $2 AND name = 'publication-key'`, wantStale: true},
		{name: "a secret deleted", statement: "DELETE FROM secrets WHERE org_id = $2 AND name = 'publication-key'", wantStale: true},
	}
}

// TestPublicationChecksGoStale checks that each change to what a scanned check read makes it stale once the change
// commits, a deletion or a stored secret's change included, and that a change to nothing it read doesn't: a run's
// lease, an object's health, another repository's rows, a secret's name.
func TestPublicationChecksGoStale(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	seedPublished(t, f)
	checks := NewPublicationStore(f.pool)
	ctx := context.Background()
	for _, tc := range slices.Concat(publicationChanges(), publicationArtifactChanges(), publicationDeletions()) {
		// The changes share the fixture, each after a check of its own, and so run in order.
		t.Run(tc.name, func(t *testing.T) {
			repoID := f.website.ID
			if tc.org {
				repoID = uuid.Nil
			}
			c := scanned(ctx, t, checks, f.olivia, f.acme.ID, repoID)
			if tc.change != nil {
				tc.change(t, f)
			} else {
				ids := strings.NewReplacer("$1", "'"+f.website.ID.String()+"'", "$2", "'"+f.acme.ID.String()+"'", "$3", "'"+f.olivia.String()+"'")
				exec(ctx, t, f.pool, ids.Replace(tc.statement))
			}
			got, err := checks.Get(ctx, c.ID)
			if err != nil || got.Stale != tc.wantStale {
				t.Errorf("Stale = %t, %v; want %t", got.Stale, err, tc.wantStale)
			}
		})
	}
}

// TestPublicationChangesTimedAtCommit checks that a change is timed as its transaction commits: one written before a
// check's scan began but committed after it, which the scan couldn't see, makes the check stale.
func TestPublicationChangesTimedAtCommit(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	checks := NewPublicationStore(f.pool)
	ctx := context.Background()
	scanned(ctx, t, checks, f.olivia, f.acme.ID, f.website.ID)
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) }) // committed already, unless the test failed first
	// A ref, not the repository's own row, which a check's start locks.
	if _, err := tx.Exec(ctx, "INSERT INTO refs (repo_id, name, org_id, sha) VALUES ($1, 'refs/heads/late', $2, $3)", f.website.ID, f.acme.ID, shaA); err != nil {
		t.Fatal(err)
	}
	c := scanned(ctx, t, checks, f.olivia, f.acme.ID, f.website.ID)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := checks.Get(ctx, c.ID); err != nil || !got.Stale {
		t.Errorf("Stale = %t, %v; want true, since the scan couldn't see the change", got.Stale, err)
	}
}

// scanned starts a check of the repository, or of the organization's own content with the zero repoID, claims it and
// finishes it clean, scanned from its claim on as the worker scans, and fails t unless it is current.
func scanned(ctx context.Context, t *testing.T, checks *PublicationStore, actor, orgID, repoID uuid.UUID) publication.Check {
	t.Helper()
	sources := publication.RepositorySources
	if repoID == uuid.Nil {
		sources = publication.OrganizationSources
	}
	c, created, err := checks.Create(ctx, actor, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: orgID, RepoID: repoID, Sources: sources})
	if err != nil || !created {
		t.Fatalf("Create() = %+v, %t, %v; want a new check", c, created, err)
	}
	claimed, found, err := checks.Claim(ctx, time.Minute)
	if err != nil || !found || claimed.ID != c.ID {
		t.Fatalf("Claim() = %+v, %t, %v; want %s", claimed, found, err, c.ID)
	}
	held, err := checks.Finish(ctx, claimed, publication.Result{State: publication.StateDone, ScannedAt: claimed.StartedAt, ReaderVersion: publication.ReaderVersion})
	if err != nil || !held {
		t.Fatalf("Finish() = %t, %v; want the claim held", held, err)
	}
	got, err := checks.Get(ctx, c.ID)
	if err != nil || !got.Cleared() {
		t.Fatalf("Get() = %+v, %v; want it clean and current", got, err)
	}
	return got
}
