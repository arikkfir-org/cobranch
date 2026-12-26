package postgres

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
)

// linkedIssueFixture is newAutoMergeFixture's once main's /cobranch.yaml changes whether a merge requires a linked
// issue, with feature's auto-merge on and ci/build successful on its head, so that only a linked issue may hold it.
type linkedIssueFixture struct {
	*jobsFixture
	is            *IssueStore
	first, second issues.Issue
}

func newLinkedIssueFixture(t *testing.T, required bool) *linkedIssueFixture {
	t.Helper()
	f := &linkedIssueFixture{jobsFixture: newAutoMergeFixture(t)}
	f.is = NewIssueStore(f.pool)
	f.first, f.second = f.createIssue(t, "Log in"), f.createIssue(t, "Sign up")
	main := pushOf(f.website.ID, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaC}},
		commit(shaC, person("Ada Author", "ada@example.com"), shaA))
	main.Requirements = []git.Requirements{{Branch: git.DefaultBranch, Annotations: []string{"ci/build"}, LinkedIssue: required}}
	main.Facts, main.MayMerge = []git.Facts{{Branch: "feature", Ahead: 1, Behind: 1}}, true
	f.push(t, main)
	if _, err := f.enable(context.Background(), auth.Principal{ID: f.olivia, DisplayName: "Olivia"}, "feature", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	f.pass(t)
	return f
}

func (f *linkedIssueFixture) createIssue(t *testing.T, title string) issues.Issue {
	t.Helper()
	issue, err := f.is.Create(context.Background(), f.olivia, issues.Issue{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindIssue, Title: title,
		Status: issues.StatusTodo, CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	return issue
}

func (f *linkedIssueFixture) describe(t *testing.T, markdown string) {
	t.Helper()
	if _, _, err := f.c.DescribeBranch(context.Background(), f.olivia, f.website.ID, "feature", code.AnyDescription, markdown); err != nil {
		t.Fatal(err)
	}
}

// issueCheck is how the live branch of name stands, and its issue check: nil without one.
func (f *linkedIssueFixture) issueCheck(t *testing.T, name string) (code.BranchStatus, *code.Check) {
	t.Helper()
	b, err := f.c.Branch(context.Background(), f.website.ID, name)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(b.Checks, func(c code.Check) bool { return c.Kind == code.CheckIssue })
	if i < 0 {
		return b.Status, nil
	}
	return b.Status, &b.Checks[i]
}

// TestRequiredIssueHoldsMerge checks, step by step, that where main requires a linked issue a branch without one is
// Blocked and out of the merge queue, and that each way to link or unlink one works its status out again without a push.
func TestRequiredIssueHoldsMerge(t *testing.T) {
	t.Parallel()
	f := newLinkedIssueFixture(t, true)
	ctx := context.Background()
	feature, err := f.is.Branch(ctx, f.acme.ID, f.website.ID, "feature")
	if err != nil {
		t.Fatal(err)
	}
	var third issues.Issue
	steps := []struct {
		name   string
		change func() error
		linked bool
	}{
		{name: "never linked", change: func() error { return nil }},
		{name: "linked by hand, as part of an issue", linked: true, change: func() error {
			_, err := f.is.Link(ctx, f.olivia, feature, f.first.ID, issues.VerbPartOf)
			return err
		}},
		{name: "unlinked by hand", change: func() error { return f.is.Unlink(ctx, f.olivia, feature, f.first.ID) }},
		{name: "described as fixing an issue", linked: true, change: func() error { f.describe(t, "Fixes ACME-2"); return nil }},
		{name: "described as part of an issue that doesn't exist yet", change: func() error { f.describe(t, "Part of ACME-3"); return nil }},
		{name: "the issue created", linked: true, change: func() error { third = f.createIssue(t, "Log out"); return nil }},
		{name: "the issue deleted", change: func() error {
			current, err := f.is.ByID(ctx, third.ID) // linking it moved it
			if err != nil {
				return err
			}
			return f.is.Delete(ctx, f.olivia, current, current.Version)
		}},
	}
	for _, s := range steps {
		if err := s.change(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		wantStatus, wantQueued := code.StatusBlocked, ""
		if s.linked {
			wantStatus, wantQueued = code.StatusReady, "b"
		}
		status, check := f.issueCheck(t, "feature")
		if queued := f.queuedHead(t, "feature"); status != wantStatus || check == nil || check.Met != s.linked || queued != wantQueued {
			t.Errorf("%s: %s with check %+v, queued at %q; want %s, met %v, queued at %q", s.name, status, check, queued, wantStatus, s.linked, wantQueued)
		}
	}
}

// TestRequiredIssueByBranchName checks that a branch whose name names an issue meets main's requirement of a linked
// issue once its first push is processed.
func TestRequiredIssueByBranchName(t *testing.T) {
	t.Parallel()
	f := newLinkedIssueFixture(t, true)
	p := pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{created("acme-1-log-in", shaB)})
	p.Facts, p.MayMerge = []git.Facts{{Branch: "acme-1-log-in", Ahead: 1, Behind: 1}}, true
	f.push(t, p)
	if status, check := f.issueCheck(t, "acme-1-log-in"); status != code.StatusReady || check == nil || !check.Met {
		t.Errorf("acme-1-log-in is %s with check %+v, want Ready with its issue linked", status, check)
	}
}

// TestIssueNotRequired checks that a branch without a linked issue is Ready where main doesn't require one, with no
// check of it, and that linking and unlinking one leave it so.
func TestIssueNotRequired(t *testing.T) {
	t.Parallel()
	f := newLinkedIssueFixture(t, false)
	for _, markdown := range []string{"", "Fixes ACME-2", ""} {
		f.describe(t, markdown)
		if status, check := f.issueCheck(t, "feature"); status != code.StatusReady || check != nil || f.queuedHead(t, "feature") != "b" {
			t.Errorf("described as %q: %s with check %+v, queued at %q; want Ready, no check, queued at b", markdown, status, check, f.queuedHead(t, "feature"))
		}
	}
}
