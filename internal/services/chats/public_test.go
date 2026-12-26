package chats_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/repos"
)

// publicIssues makes f's organization public, where public access is allowed, with website, which
// ACME-7 belongs to, a public repository, and adds ACME-8, attached to the private repository secret, and ACME-9,
// attached to none.
func publicIssues(t *testing.T, f *issueFixture) (secret uuid.UUID) {
	t.Helper()
	secret = uuid.New()
	o := f.grants.o
	o.Repos[secret] = f.org
	o.AllowPublicAccess(true)
	o.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.org)
	o.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website)
	f.store.SetIssue(chats.Subject{OrgID: f.org, Number: 8, IssueIdentifier: "ACME-8", IssueRepoID: secret, OrgSlug: "acme"})
	f.store.SetIssue(chats.Subject{OrgID: f.org, Number: 9, IssueIdentifier: "ACME-9", OrgSlug: "acme"})
	return secret
}

// TestVisitorsReadIssueChats checks that a visitor, and anyone a public repository's issues reach, reads the chat of an
// issue attached to the public repository, but not of one attached to a private repository or to none.
func TestVisitorsReadIssueChats(t *testing.T) {
	anyone := chats.Viewer{Principal: auth.Anonymous}
	for _, tc := range []struct {
		name   string
		viewer func(f *issueFixture) chats.Viewer
		number int
		want   error
	}{
		{"a visitor reads the public repository's issue's", func(*issueFixture) chats.Viewer { return anyone }, 7, nil},
		{"but not a private repository's", func(*issueFixture) chats.Viewer { return anyone }, 8, repos.ErrNotFound},
		{"nor one attached to none", func(*issueFixture) chats.Viewer { return anyone }, 9, repos.ErrNotFound},
		{"nor one that isn't there", func(*issueFixture) chats.Viewer { return anyone }, 10, repos.ErrNotFound},
		{"a guest reads the public repository's issue's", func(f *issueFixture) chats.Viewer { return f.gus }, 7, nil},
		{"but not a private repository's", func(f *issueFixture) chats.Viewer { return f.gus }, 8, repos.ErrNotFound},
		{"a developer of the public repository reads no other's", func(f *issueFixture) chats.Viewer { return f.mem }, 8, repos.ErrNotFound},
		{"an owner reads every issue's", func(f *issueFixture) chats.Viewer { return f.oz }, 8, nil},
		{"with a repository or without", func(f *issueFixture) chats.Viewer { return f.oz }, 9, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIssueFixture(t)
			publicIssues(t, f)
			f.start(t, f.mem, "Hi")
			ctx := context.Background()
			subj, err := f.service.Issue(ctx, tc.viewer(f), f.org, tc.number)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Issue() = %v, want %v", err, tc.want)
			}
			if err != nil {
				return
			}
			page, err := f.service.Threads(ctx, tc.viewer(f), subj, uuid.Nil, 10)
			if err != nil || (tc.number == 7 && len(page.Threads) != 1) {
				t.Errorf("Threads() = %+v, %v; want ACME-7's thread", page, err)
			}
		})
	}
}

// TestVisitorsPostInNoIssueChat checks that a visitor who reads an issue's chat posts nothing there.
func TestVisitorsPostInNoIssueChat(t *testing.T) {
	anyone := chats.Viewer{Principal: auth.Anonymous}
	f := newIssueFixture(t)
	publicIssues(t, f)
	th := f.start(t, f.mem, "Hi")
	ctx := context.Background()
	if _, err := f.service.StartThread(ctx, anyone, f.issue, chats.ThreadInput{Body: "Spam"}); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("StartThread() = %v, want %v", err, auth.ErrForbidden)
	}
	if _, err := f.service.Post(ctx, anyone, f.issue, th.ID, chats.MessageInput{Body: "Spam"}); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("Post() = %v, want %v", err, auth.ErrForbidden)
	}
}

// TestVisitorsLoseAMovedIssuesChat checks that a visitor's updates of an issue's chat end once the issue moves to a
// private repository.
func TestVisitorsLoseAMovedIssuesChat(t *testing.T) {
	anyone := chats.Viewer{Principal: auth.Anonymous}
	f := newIssueFixture(t)
	secret := publicIssues(t, f)
	f.start(t, f.mem, "Hi")
	ctx := context.Background()
	if list, err := f.service.Updates(ctx, anyone, f.issue, 0, 0); err != nil || len(list) != 1 {
		t.Fatalf("Updates() = %+v, %v; want the thread started", list, err)
	}
	moved := f.issue
	moved.IssueRepoID = secret
	f.store.SetIssue(moved)
	if _, err := f.service.Updates(ctx, anyone, f.issue, 0, 0); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Updates() once moved = %v, want %v", err, repos.ErrNotFound)
	}
}
