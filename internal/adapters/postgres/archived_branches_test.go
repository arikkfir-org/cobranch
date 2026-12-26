package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/repos"
)

// TestCodeStoreArchivedBranchNamed runs its cases in order over one codeFixture, each pushing updates first: the
// branch of a name archived last answers, and none does while a branch of that name is live.
func TestCodeStoreArchivedBranchNamed(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx := context.Background()
	tests := []struct {
		name     string
		updates  []git.RefUpdate
		branch   string
		wantHead string
	}{
		{name: "a branch a push archived", branch: "old", wantHead: shaA},
		{name: "a live branch", branch: "feature"},
		{name: "a name no branch had", branch: "nothing"},
		{name: "an archived branch's name, live again", updates: []git.RefUpdate{{Name: "refs/heads/old", Old: git.ZeroSHA, New: f.shaD}}, branch: "old"},
		{name: "the same name archived again", updates: []git.RefUpdate{{Name: "refs/heads/old", Old: f.shaD, New: git.ZeroSHA}}, branch: "old",
			wantHead: f.shaD},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.updates != nil {
				if err := f.g.Record(ctx, pushOf(f.website.ID, f.olivia, "", tt.updates)); err != nil {
					t.Fatal(err)
				}
			}
			got, err := f.c.ArchivedBranchNamed(ctx, f.website.ID, tt.branch)
			if tt.wantHead == "" {
				if !errors.Is(err, repos.ErrNotFound) {
					t.Errorf("ArchivedBranchNamed(%s) = %+v, %v, want %v", tt.branch, got, err, repos.ErrNotFound)
				}
				return
			}
			if err != nil || got.Head != tt.wantHead || got.Commit == nil || got.Commit.SHA != tt.wantHead || got.ArchivedAt.IsZero() ||
				got.ArchivedBy == nil || got.ArchivedBy.ID != f.olivia || got.Merge != nil || got.Cause != git.ArchivePushed || got.Base != f.shaD {
				t.Errorf("ArchivedBranchNamed(%s) = %+v, %v, want it at %s, archived by Olivia's push while main was at d, never merged",
					tt.branch, got, err, tt.wantHead[:1])
			}
		})
	}
}

// archivedFixture is a codeFixture whose website has three archived branches, in the order they were archived: old,
// which Olivia's push archived and whose head Max wrote; feature, which Max merged at its head, works on issue 1 and
// was archived as he asked; and stray, which Olivia's push archived.
type archivedFixture struct {
	*codeFixture
	old, feature, stray code.ArchivedBranch
}

func newArchivedFixture(t *testing.T) *archivedFixture {
	t.Helper()
	f := &archivedFixture{codeFixture: newCodeFixture(t)}
	ctx := context.Background()
	issue, err := NewIssueStore(f.pool).Create(ctx, f.olivia, issues.Issue{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindIssue, Title: "Log in",
		Status: issues.StatusTodo, CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{"UPDATE commits SET author_id = $1 WHERE repo_id = $2 AND sha = $3", []any{f.max, f.website.ID, shaA}},
		{"UPDATE branches SET merged_head = head, merged_base = $1, merged_by = $2, merged_at = now() WHERE repo_id = $3 AND name = 'feature'",
			[]any{f.shaD, f.max, f.website.ID}},
		{"INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, issue_key) SELECT b.id, $1, $2, 'hand', o.issue_key FROM branches b " +
			"JOIN organizations o ON o.id = b.org_id WHERE b.repo_id = $3 AND b.name = 'feature'",
			[]any{f.acme.ID, issue.ID, f.website.ID}},
	} {
		if _, err := f.pool.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	asked := pushOf(f.website.ID, f.max, "", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaC, New: git.ZeroSHA}})
	asked.Transport = git.TransportAPI
	pushed := pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/stray", Old: f.shaE, New: git.ZeroSHA}})
	for _, p := range []git.Push{asked, pushed} {
		if err := f.g.Record(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	for name, into := range map[string]*code.ArchivedBranch{"old": &f.old, "feature": &f.feature, "stray": &f.stray} {
		if *into, err = f.c.ArchivedBranchNamed(ctx, f.website.ID, name); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestCodeStoreArchivedBranches(t *testing.T) {
	t.Parallel()
	f := newArchivedFixture(t)
	merged, unmerged := true, false
	tests := []struct {
		name   string
		repoID uuid.UUID
		filter code.ArchivedFilter
		before code.ArchivedCursor
		limit  int
		want   []string
	}{
		{name: "the latest archived first", limit: 10, want: []string{"stray", "feature", "old"}},
		{name: "as many as asked", limit: 2, want: []string{"stray", "feature"}},
		{name: "before a cursor", before: code.ArchivedCursor{At: f.feature.ArchivedAt, ID: f.feature.ID}, limit: 10, want: []string{"old"}},
		{name: "part of a name, ignoring case", filter: code.ArchivedFilter{NamePart: "EAT"}, limit: 10, want: []string{"feature"}},
		{name: "a name's wildcards are no wildcards", filter: code.ArchivedFilter{NamePart: "%"}, limit: 10},
		{name: "merged at their head", filter: code.ArchivedFilter{Merged: &merged}, limit: 10, want: []string{"feature"}},
		{name: "not merged at their head", filter: code.ArchivedFilter{Merged: &unmerged}, limit: 10, want: []string{"stray", "old"}},
		{name: "a person's: archived, merged or head written", filter: code.ArchivedFilter{PersonID: f.max}, limit: 10, want: []string{"feature", "old"}},
		{name: "another person's", filter: code.ArchivedFilter{PersonID: f.olivia}, limit: 10, want: []string{"stray", "old"}},
		{name: "an issue's", filter: code.ArchivedFilter{IssueNumber: 1}, limit: 10, want: []string{"feature"}},
		{name: "an issue there is none of", filter: code.ArchivedFilter{IssueNumber: 2}, limit: 10},
		{name: "from a time on and before another", filter: code.ArchivedFilter{Since: f.feature.ArchivedAt, Until: f.stray.ArchivedAt}, limit: 10,
			want: []string{"feature"}},
		{name: "filters together", filter: code.ArchivedFilter{NamePart: "o", PersonID: f.olivia, Merged: &unmerged}, limit: 10, want: []string{"old"}},
		{name: "another repository's", repoID: f.secret.ID, limit: 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repoID := tt.repoID
			if repoID == uuid.Nil {
				repoID = f.website.ID
			}
			got, err := f.c.ArchivedBranches(context.Background(), repoID, tt.filter, tt.before, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, b := range got {
				names = append(names, b.Name)
			}
			if !slices.Equal(names, tt.want) {
				t.Errorf("ArchivedBranches() = %v, want %v", names, tt.want)
			}
		})
	}
}

func TestCodeStoreArchivedBranch(t *testing.T) {
	t.Parallel()
	f := newArchivedFixture(t)
	ctx := context.Background()
	got, err := f.c.ArchivedBranch(ctx, f.website.ID, f.feature.ID)
	if err != nil || got.Name != "feature" || got.Head != shaC || got.Commit == nil || got.Commit.SHA != shaC || got.Cause != git.ArchiveRequested ||
		got.ArchivedBy == nil || got.ArchivedBy.ID != f.max || got.Base != f.shaD || !got.Merged() || got.Merge.By == nil || got.Merge.By.ID != f.max {
		t.Errorf("ArchivedBranch(feature) = %+v, %v, want it at c, archived as Max asked while main was at d, merged by him", got, err)
	}
	live, err := f.c.Branch(ctx, f.website.ID, git.DefaultBranch)
	if err != nil {
		t.Fatal(err)
	}
	for name, at := range map[string][2]uuid.UUID{"a live branch's ID": {f.website.ID, live.ID}, "another repository's": {f.secret.ID, f.feature.ID},
		"an ID no branch has": {f.website.ID, uuid.New()}} {
		if got, err := f.c.ArchivedBranch(ctx, at[0], at[1]); !errors.Is(err, repos.ErrNotFound) {
			t.Errorf("ArchivedBranch(%s) = %+v, %v, want %v", name, got, err, repos.ErrNotFound)
		}
	}
}

func TestCodeStoreArchivedBranchCount(t *testing.T) {
	t.Parallel()
	f := newArchivedFixture(t)
	for name, tt := range map[string]struct {
		repoID uuid.UUID
		want   int
	}{"a repository's archived branches, without its live ones": {f.website.ID, 3}, "a repository with none": {f.secret.ID, 0}} {
		if got, err := f.c.ArchivedBranchCount(context.Background(), tt.repoID); err != nil || got != tt.want {
			t.Errorf("%s: ArchivedBranchCount = %d, %v, want %d", name, got, err, tt.want)
		}
	}
}

func TestIssueStoreArchivedBranch(t *testing.T) {
	t.Parallel()
	f := newArchivedFixture(t)
	ctx := context.Background()
	is := NewIssueStore(f.pool)
	got, err := is.ArchivedBranch(ctx, f.acme.ID, f.website.ID, f.feature.ID)
	if err != nil || got.ID != f.feature.ID || got.Name != "feature" || got.Repository.ID != f.website.ID || len(got.Links) != 1 ||
		got.Links[0].IssueID == uuid.Nil || got.Links[0].LinkOrigin != issues.LinkOriginHand {
		t.Errorf("ArchivedBranch(feature) = %+v, %v, want it with the issue it was linked to by hand", got, err)
	}
	if got, err := is.ArchivedBranch(ctx, f.acme.ID, f.website.ID, f.stray.ID); err != nil || len(got.Links) != 0 {
		t.Errorf("ArchivedBranch(stray) = %+v, %v, want it with no link", got, err)
	}
	live, err := f.c.Branch(ctx, f.website.ID, git.DefaultBranch)
	if err != nil {
		t.Fatal(err)
	}
	for name, at := range map[string][2]uuid.UUID{"a live branch's ID": {f.website.ID, live.ID}, "another repository's": {f.secret.ID, f.feature.ID},
		"an ID no branch has": {f.website.ID, uuid.New()}} {
		if got, err := is.ArchivedBranch(ctx, f.acme.ID, at[0], at[1]); !errors.Is(err, issues.ErrBranchNotFound) {
			t.Errorf("ArchivedBranch(%s) = %+v, %v, want %v", name, got, err, issues.ErrBranchNotFound)
		}
	}
}
