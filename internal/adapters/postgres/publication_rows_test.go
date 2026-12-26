package postgres

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/publication"
)

// seedPublished gives f's website, beside the runs, deliveries and environments of its pushes, a description, a run's
// step that ended with a reason, an environment's object, a deleted environment, a review, an issue with a label and an
// old title, its chat with a deleted message, a thread of a branch's chat, a branch's description, an archived branch
// with one, an artifact marked public with two versions, one nobody marked public, and one open and one closed on the
// issue; and secret an issue of its own.
func seedPublished(t *testing.T, f *jobsFixture) {
	t.Helper()
	ctx := context.Background()
	repo := f.website.ID
	f.pushTwoDeliveries(t)
	f.push(t, pushOf(repo, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/ci", Old: git.ZeroSHA, New: shaC}}, commit(shaC, person("Olivia", "olivia@example.com"), shaB)),
		tip(t, "ci", "blob-2", jobsFile))
	if _, err := f.c.SubmitReview(ctx, f.max, repo, shaB, code.ReviewInput{State: code.ReviewApproved, Body: "Ship it with review-secret"}); err != nil {
		t.Fatal(err)
	}
	issue, label, issueThread, branchThread := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(ctx, t, f.pool, "UPDATE repositories SET description = 'The website' WHERE id = $1", repo)
	exec(ctx, t, f.pool, "INSERT INTO job_run_steps (run_id, position, name, state, reason) SELECT id, 0, 'build', 'failed', 'step-secret' FROM job_runs WHERE repo_id = $1", repo)
	exec(ctx, t, f.pool, `INSERT INTO environment_objects (environment_id, position, api_group, version, kind, namespace, name, uid, message)
		SELECT id, 0, 'apps', 'v1', 'Deployment', namespace, 'web', 'u1', 'object-secret' FROM environments WHERE repo_id = $1 AND branch = 'main'`, repo)
	exec(ctx, t, f.pool, `INSERT INTO environments (id, org_id, repo_id, target_id, branch, namespace, service_account, deleted_at)
		SELECT $2, org_id, repo_id, target_id, branch, 'deleted-environment-secret', service_account, now() FROM environments WHERE repo_id = $1 AND branch = 'main'`,
		repo, uuid.New())
	exec(ctx, t, f.pool, "INSERT INTO issues (id, org_id, repo_id, number, title, description) VALUES ($1, $2, $3, 7, 'Rotate the key', 'issue-secret')",
		issue, f.acme.ID, repo)
	exec(ctx, t, f.pool, "INSERT INTO issues (id, org_id, repo_id, number, title) VALUES ($1, $2, $3, 8, 'other-repository-secret')", uuid.New(), f.acme.ID, f.secret.ID)
	exec(ctx, t, f.pool, `INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, 'issue.updated', $2, '{"title": "old \"title-secret\""}', $3)`,
		f.olivia, issue, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO labels (id, org_id, name, description) VALUES ($1, $2, 'leak', 'label-secret')", label, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO labels (id, org_id, name, description) VALUES ($1, $2, 'unused', 'unused-label-secret')", uuid.New(), f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO issue_labels (issue_id, label_id) VALUES ($1, $2)", issue, label)
	exec(ctx, t, f.pool, "INSERT INTO chat_threads (id, org_id, issue_id) VALUES ($1, $2, $3)", issueThread, f.acme.ID, issue)
	exec(ctx, t, f.pool, "INSERT INTO chat_messages (id, thread_id, org_id, author_id, body) VALUES ($1, $2, $3, $4, 'comment-secret')",
		uuid.Must(uuid.NewV7()), issueThread, f.acme.ID, f.olivia)
	exec(ctx, t, f.pool, "INSERT INTO chat_messages (id, thread_id, org_id, author_id, body, deleted_at) VALUES ($1, $2, $3, $4, '', now())",
		uuid.Must(uuid.NewV7()), issueThread, f.acme.ID, f.olivia)
	exec(ctx, t, f.pool, `INSERT INTO chat_threads (id, org_id, repo_id, branch_id, sha, path, start_line, end_line)
		SELECT $1, $2, $3, id, $4, 'README.md', 1, 1 FROM branches WHERE repo_id = $3 AND name = 'feature/login'`, branchThread, f.acme.ID, repo, shaB)
	exec(ctx, t, f.pool, "INSERT INTO chat_messages (id, thread_id, org_id, author_id, body) VALUES ($1, $2, $3, $4, 'thread-secret')",
		uuid.Must(uuid.NewV7()), branchThread, f.acme.ID, f.max)
	exec(ctx, t, f.pool, "UPDATE branches SET description = 'description-secret' WHERE repo_id = $1 AND name = 'feature/login'", repo)
	exec(ctx, t, f.pool, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at, archived_at, archive_cause, description)
		VALUES ($1, $2, $3, 'archived-branch-secret', $4, now(), now(), now(), 'request', 'archived-description-secret')`, uuid.New(), f.acme.ID, repo, shaA)
	public, private := uuid.New(), uuid.New()
	exec(ctx, t, f.pool, `INSERT INTO artifacts (id, org_id, repo_id, title, summary, kind, public_access) VALUES
		($1, $3, $4, 'Release notes', 'artifact-summary-secret', 'document', 'view'), ($2, $3, $4, 'Draft', 'private-artifact-secret', 'document', 'none')`,
		public, private, f.acme.ID, repo)
	exec(ctx, t, f.pool, `INSERT INTO artifact_versions (artifact_id, number, id, media_type, body, note) VALUES
		($1, 1, $3, 'text/markdown', 'version-1-secret', ''), ($1, 2, $4, 'text/markdown', 'version 2', 'note-secret'),
		($2, 1, $5, 'text/markdown', 'private-version-secret', '')`,
		public, private, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()))
	open, closed := uuid.New(), uuid.New()
	exec(ctx, t, f.pool, `INSERT INTO artifacts (id, org_id, title, summary, kind) VALUES ($1, $3, 'Open on the issue', 'open-artifact-secret', 'document'),
		($2, $3, 'Closed on the issue', 'closed-artifact-secret', 'document')`, open, closed, f.acme.ID)
	exec(ctx, t, f.pool, `INSERT INTO artifact_versions (artifact_id, number, id, media_type, body) VALUES
		($1, 1, uuidv7(), 'text/markdown', 'open-version-secret'), ($2, 1, uuidv7(), 'text/markdown', 'closed-version-secret')`, open, closed)
	exec(ctx, t, f.pool, "INSERT INTO issue_artifacts (issue_id, artifact_id, org_id, open_to_readers) VALUES ($1, $2, $4, true), ($1, $3, $4, false)",
		issue, open, closed, f.acme.ID)
}

// publishedFields are fields a walk of seedPublished's website reads, each by its row's kind, number, path and field
// name, and what it holds.
var publishedFields = []struct{ at, holds string }{
	{"repository #0  description", "The website"},
	{"annotation #0 delivery/production summary", "Queued"},
	{"run #1  steps", "build: step-secret"},
	{"run #1  definition", "make"},
	{"run #1  trigger", "push"},
	{"issue #7  description", "issue-secret"},
	{"issue #7  activity", `old "title-secret"`},
	{"label #0 leak description", "label-secret"},
	{"comment #7  body", "comment-secret"},
	{"comment #0 feature/login body", "thread-secret"},
	{"review #0  body", "review-secret"},
	{"delivery #1  trigger", "push"},
	{"environment #0 main objects", "Deployment shop/web object-secret"},
	{"environment #0 feature/login namespace", "shop-feature-login"},
	{"branch #0  name", "archived-branch-secret"},
	{"branch #0 feature/login description", "description-secret"},
	{"branch #0  description", "archived-description-secret"},
	{"artifact #0  title", "Release notes"},
	{"artifact #0  summary", "artifact-summary-secret"},
	{"artifact #0  summary", "open-artifact-secret"},
	{"artifact #1  body", "version-1-secret"},
	{"artifact #1  body", "open-version-secret"},
	{"artifact #2  note", "note-secret"},
}

// TestPublicationStoreWalk checks that a walk reads every source the repository publishes, the fields of each kind of
// row with where in the row they are, and nothing of another repository's, a deleted message or environment, or a
// label no issue bears.
func TestPublicationStoreWalk(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	seedPublished(t, f)
	checks := NewPublicationStore(f.pool)
	var rows []publication.Row
	err := checks.Walk(context.Background(), f.acme.ID, f.website.ID, publication.RepositorySources, func(r publication.Row) error {
		rows = append(rows, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]string{}
	counts := map[publication.ObjectKind]int{}
	for _, r := range rows {
		counts[r.Kind]++
		if r.ID == uuid.Nil {
			t.Errorf("a %s row without its ID", r.Kind)
		}
		for _, field := range r.Fields {
			read[fmt.Sprintf("%s #%d %s %s", r.Kind, r.Number, r.Path, field.Name)] += string(field.Content) + "\n"
		}
	}
	for _, tc := range publishedFields {
		if !strings.Contains(read[tc.at], tc.holds) {
			t.Errorf("%s = %q, want it to hold %q", tc.at, read[tc.at], tc.holds)
		}
	}
	all := fmt.Sprint(read)
	for _, unread := range []string{"other-repository-secret", "unused-label-secret", "deleted-environment-secret", "private-artifact-secret",
		"private-version-secret", "closed-artifact-secret", "closed-version-secret"} {
		if strings.Contains(all, unread) {
			t.Errorf("the walk read %q", unread)
		}
	}
	if counts[publication.ObjectComment] != 2 || counts[publication.ObjectIssue] != 1 || counts[publication.ObjectLabel] != 1 ||
		counts[publication.ObjectEnvironment] != 2 || counts[publication.ObjectRepository] != 1 || counts[publication.ObjectReview] != 1 ||
		counts[publication.ObjectArtifact] != 5 || counts[publication.ObjectBranch] != 3 {
		t.Errorf("rows by kind = %v, want two comments, one issue, label and review, two environments, an archived branch and two "+
			"branches' descriptions, an artifact and its two versions, and one open on the issue and its version", counts)
	}
}

// TestPublicationStoreWalkSources checks that a walk reads only the sources it is asked for.
func TestPublicationStoreWalkSources(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	seedPublished(t, f)
	checks := NewPublicationStore(f.pool)
	for _, tc := range []struct {
		name    string
		sources []publication.Source
		want    []publication.ObjectKind
	}{
		{name: "the history alone", sources: []publication.Source{publication.SourceGit}},
		{name: "issues", sources: []publication.Source{publication.SourceIssues},
			want: []publication.ObjectKind{publication.ObjectIssue, publication.ObjectLabel, publication.ObjectComment}},
		{name: "jobs and deliveries", sources: []publication.Source{publication.SourceJobs, publication.SourceDeliveries},
			want: []publication.ObjectKind{publication.ObjectRun, publication.ObjectDelivery, publication.ObjectEnvironment}},
		{name: "artifacts", sources: []publication.Source{publication.SourceArtifacts}, want: []publication.ObjectKind{publication.ObjectArtifact}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var kinds []publication.ObjectKind
			err := checks.Walk(context.Background(), f.acme.ID, f.website.ID, tc.sources, func(r publication.Row) error {
				if len(kinds) == 0 || kinds[len(kinds)-1] != r.Kind {
					kinds = append(kinds, r.Kind)
				}
				return nil
			})
			if err != nil || fmt.Sprint(kinds) != fmt.Sprint(tc.want) {
				t.Errorf("Walk(%v) read %v, %v; want %v", tc.sources, kinds, err, tc.want)
			}
		})
	}
}

// TestPublicationStoreRuns checks that the repository's runs are listed with their numbers and jobs, and that a run
// row's group is its job.
func TestPublicationStoreRuns(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	seedPublished(t, f)
	ctx := context.Background()
	checks := NewPublicationStore(f.pool)
	runs, err := checks.Runs(ctx, f.acme.ID, f.website.ID)
	if err != nil || len(runs) == 0 {
		t.Fatalf("Runs() = %v, %v; want the website's", runs, err)
	}
	err = checks.Walk(ctx, f.acme.ID, f.website.ID, []publication.Source{publication.SourceJobs}, func(r publication.Row) error {
		if run, found := runs[r.ID]; !found || run.Number != r.Number || run.JobID != r.Group || run.JobID == uuid.Nil {
			t.Errorf("run row %+v, listed as %+v, %t; want its number and its job as its group", r, run, found)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if other, err := checks.Runs(ctx, f.acme.ID, f.secret.ID); err != nil || len(other) != 0 {
		t.Errorf("Runs() of a repository without runs = %v, %v", other, err)
	}
}
