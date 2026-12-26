package issues_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

func TestNamed(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		want      int
		ok        bool
	}{
		{"acme-42-login", "ACME", 42, true},
		{"alice/ACME-42", "ACME", 42, true},
		{"fix/acme-42_retry", "ACME", 42, true},
		{"ACME-7", "ACME", 7, true},
		{"acme-420", "ACME", 420, true},
		{"acme-42-then-acme-7", "ACME", 42, true},
		{"xacme-42", "ACME", 0, false},
		{"acme-42x", "ACME", 0, false},
		{"acme-0", "ACME", 0, false},
		{"acme-042", "ACME", 0, false},
		{"acme-", "ACME", 0, false},
		{"acme-99999999999", "ACME", 0, false},
		{"globe-3", "ACME", 0, false},
		{"main", "ACME", 0, false},
		{"acme-1", "", 0, false},
		{"a1-5", "A1", 5, true},
		{"über/acme-42", "ACME", 42, true},
		{"acme-42—retry", "ACME", 42, true},
		{"caféacme-42", "ACME", 0, false},
		{"acme-42é", "ACME", 0, false},
		{"acme-42٣", "ACME", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := issues.IssueNumberIn(tc.name, tc.key)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("Named(%q, %q) = %d, %v, want %d, %v", tc.name, tc.key, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// writer is Wren, of a custom role of Acme that writes issues and reads repositories but reads no issues.
func (f *fixture) writer() issues.Viewer {
	wren := user("Wren")
	f.orgs.AddUser(wren.ID, wren.DisplayName)
	role := orgs.Role{ID: uuid.New(), Name: "Writer", OrgID: f.acme.ID, Permissions: []string{orgs.PermView, orgs.PermRead, issues.PermWrite, repos.PermRead}}
	f.orgs.RoleList = append(f.orgs.RoleList, role)
	f.orgs.AddMember(f.acme.ID, wren.ID, role.ID)
	return wren
}

// linkCase is a case of TestLink: who links which branch to which issue, with what verb, and what follows.
type linkCase struct {
	name   string
	viewer func(f *fixture) issues.Viewer
	branch string
	repo   func(f *fixture) uuid.UUID
	number int
	verb   issues.Verb
	want   error
	status issues.Status
}

func TestLink(t *testing.T) {
	for _, tc := range []linkCase{
		{"a member links a branch", func(f *fixture) issues.Viewer { return f.max }, "login", func(f *fixture) uuid.UUID { return f.website.ID }, 1, "", nil,
			issues.StatusInProgress},
		{"a member links a branch as part of the issue", func(f *fixture) issues.Viewer { return f.max }, "login",
			func(f *fixture) uuid.UUID { return f.website.ID }, 1, issues.VerbPartOf, nil, issues.StatusInProgress},
		{"a new branch of a delivered issue opens it again", func(f *fixture) issues.Viewer { return f.max }, "login", func(f *fixture) uuid.UUID { return f.website.ID }, 2,
			"", nil, issues.StatusInProgress},
		{"a guest", func(f *fixture) issues.Viewer { return f.gwen }, "login", func(f *fixture) uuid.UUID { return f.website.ID }, 1, "", auth.ErrForbidden,
			issues.StatusBacklog},
		{"a writer who reads no issues", (*fixture).writer, "login", func(f *fixture) uuid.UUID { return f.website.ID }, 1, "", nil, issues.StatusInProgress},
		{"a repository the viewer doesn't read", func(f *fixture) issues.Viewer { return f.max }, "deploy", func(f *fixture) uuid.UUID { return f.secret.ID },
			1, "", issues.ErrBranchNotFound, issues.StatusBacklog},
		{"no such branch", func(f *fixture) issues.Viewer { return f.max }, "nope", func(f *fixture) uuid.UUID { return f.website.ID }, 1, "",
			issues.ErrBranchNotFound, issues.StatusBacklog},
		{"the default branch", func(f *fixture) issues.Viewer { return f.olivia }, "main", func(f *fixture) uuid.UUID { return f.website.ID }, 1, "",
			&orgs.ValidationError{}, issues.StatusBacklog},
		{"a branch only Cobranch writes", func(f *fixture) issues.Viewer { return f.olivia }, "cobranch/queue/1",
			func(f *fixture) uuid.UUID { return f.website.ID }, 1, "", &orgs.ValidationError{}, issues.StatusBacklog},
		{"no such issue", func(f *fixture) issues.Viewer { return f.max }, "login", func(f *fixture) uuid.UUID { return f.website.ID }, 9, "",
			&orgs.ValidationError{}, issues.StatusBacklog},
		{"no such verb", func(f *fixture) issues.Viewer { return f.max }, "login", func(f *fixture) uuid.UUID { return f.website.ID }, 1, "closes",
			&orgs.ValidationError{}, issues.StatusBacklog},
	} {
		t.Run(tc.name, func(t *testing.T) { runLinkCase(t, tc) })
	}
}

// runLinkCase links as tc says, in a fixture with ACME-1, open, and ACME-2, delivered, and branches of website and
// of secret, and checks the link, the issue's status and its events.
func runLinkCase(t *testing.T, tc linkCase) {
	t.Helper()
	f := newFixture(t)
	first := f.create(t, f.olivia, issues.Input{Title: "Log in"})
	done := f.create(t, f.olivia, issues.Input{Title: "Done", Status: issues.StatusDelivered})
	f.store.AddBranch(f.website.ID, "login")
	f.store.AddBranch(f.website.ID, "main")
	f.store.AddBranch(f.secret.ID, "deploy")
	f.store.AddBranch(f.website.ID, "cobranch/queue/1")
	ctx := context.Background()
	link, err := f.service.Link(ctx, tc.viewer(f), f.acme.ID, tc.repo(f), tc.branch, tc.number, tc.verb)
	if failed(t, "Link", err, tc.want) {
		if got, _ := f.store.ByID(ctx, first.ID); got.Status != tc.status {
			t.Fatalf("the issue is %s, want %s", got.Status, tc.status)
		}
		return
	}
	verb, verbOrigin := issues.VerbFixes, issues.VerbOriginText
	if tc.verb != "" {
		verb, verbOrigin = tc.verb, issues.VerbOriginHand
	}
	if link.LinkOrigin != issues.LinkOriginHand || link.Verb != verb || link.VerbOrigin != verbOrigin || link.Issue.Number != tc.number ||
		link.Issue.Status != tc.status {
		t.Fatalf("Link = %+v", link)
	}
	want := []string{"issue.created", "issue.branch_linked", "issue.changed"}
	if got := kinds(f.store.Events[link.Issue.ID]); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if tc.number == done.Number && link.Issue.ClosedAt != nil {
		t.Fatalf("the issue opened again, but closed at %v", link.Issue.ClosedAt)
	}
}

// TestManyLinksAndUnlink checks that a branch links to two issues and sets the verb of one, then unlinks it and links
// it again, each change recorded once however often it is asked.
func TestManyLinksAndUnlink(t *testing.T) {
	f := newFixture(t)
	first := f.create(t, f.olivia, issues.Input{Title: "Log in"})
	second := f.create(t, f.olivia, issues.Input{Title: "Sign up", Status: issues.StatusInReview})
	f.store.AddBranch(f.website.ID, "login")
	linkTwoIssues(t, f, first, second)
	unlinkTheSecond(t, f, first, second)
}

// linkTwoIssues links branch login to the first issue twice, then to the second, which a person had set In review and
// which follows the branch to In progress, and sets the second link's verb to part-of twice.
func linkTwoIssues(t *testing.T, f *fixture, first, second issues.Issue) {
	t.Helper()
	ctx := context.Background()
	for range 2 {
		if _, err := f.service.Link(ctx, f.max, f.acme.ID, f.website.ID, "login", first.Number, ""); err != nil {
			t.Fatal(err)
		}
	}
	if got := kinds(f.store.Events[first.ID]); !slices.Equal(got, []string{"issue.created", "issue.branch_linked", "issue.changed"}) {
		t.Fatalf("linking twice: events %v", got)
	}
	link, err := f.service.Link(ctx, f.max, f.acme.ID, f.website.ID, "login", second.Number, "")
	if err != nil {
		t.Fatal(err)
	}
	if link.Issue.Status != issues.StatusInProgress || link.Issue.StatusOrigin != issues.StatusOriginBranches {
		t.Fatalf("an issue set In review by hand is %s, set by %s, after a link; want in_progress, by its branches", link.Issue.Status, link.Issue.StatusOrigin)
	}
	if got := kinds(f.store.Events[first.ID]); len(got) != 3 {
		t.Fatalf("linking a second issue changed the first: events %v", got)
	}
	// Setting the verb records it, once.
	for range 2 {
		if link, err = f.service.Link(ctx, f.max, f.acme.ID, f.website.ID, "login", second.Number, issues.VerbPartOf); err != nil {
			t.Fatal(err)
		}
	}
	if link.Verb != issues.VerbPartOf || link.VerbOrigin != issues.VerbOriginHand || link.LinkOrigin != issues.LinkOriginHand {
		t.Fatalf("Link with a verb = %+v", link)
	}
	events := f.store.Events[second.ID]
	if b := events[len(events)-1].Branch; len(events) != 4 || b.Verb != issues.VerbPartOf || b.PreviousVerb != issues.VerbFixes {
		t.Fatalf("the second issue's events after the verb %+v", events)
	}
	links, err := f.service.OfBranch(ctx, f.max, f.acme.ID, f.website.ID, "login")
	if err != nil || len(links) != 2 || links[0].Issue.ID != first.ID || links[1].Issue.ID != second.ID {
		t.Fatalf("OfBranch = %+v, %v; want the first issue fixed, then the second", links, err)
	}
}

// unlinkTheSecond unlinks branch login from the second issue twice, after a guest and an issue that isn't are refused,
// then links it again by hand.
func unlinkTheSecond(t *testing.T, f *fixture, first, second issues.Issue) {
	t.Helper()
	ctx := context.Background()
	if err := f.service.Unlink(ctx, f.gwen, f.acme.ID, f.website.ID, "login", second.Number); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("a guest's Unlink = %v", err)
	}
	if err := f.service.Unlink(ctx, f.max, f.acme.ID, f.website.ID, "login", 9); !errors.As(err, new(*orgs.ValidationError)) {
		t.Fatalf("Unlink of no such issue = %v", err)
	}
	for range 2 {
		if err := f.service.Unlink(ctx, f.max, f.acme.ID, f.website.ID, "login", second.Number); err != nil {
			t.Fatal(err)
		}
	}
	if got := kinds(f.store.Events[second.ID]); !slices.Equal(got, []string{"issue.created", "issue.branch_linked", "issue.changed", "issue.branch_linked",
		"issue.branch_unlinked"}) {
		t.Fatalf("the second issue's events %v", got)
	}
	links, err := f.service.OfBranch(ctx, f.max, f.acme.ID, f.website.ID, "login")
	if err != nil || len(links) != 1 || links[0].Issue.ID != first.ID {
		t.Fatalf("OfBranch after the unlink = %+v, %v; want the first issue alone", links, err)
	}
	// A link by hand undoes the unlink.
	if link, err := f.service.Link(ctx, f.max, f.acme.ID, f.website.ID, "login", second.Number, ""); err != nil || link.Verb != issues.VerbFixes {
		t.Fatalf("Link after the unlink = %+v, %v", link, err)
	}
}

// shipFixture is fixture with issue ACME-1, which Olivia linked branches ship of website and of secret to, and
// branch other of website, unlinked.
func shipFixture(t *testing.T) (*fixture, issues.Issue) {
	t.Helper()
	f := newFixture(t)
	issue := f.create(t, f.olivia, issues.Input{Title: "Ship it", RepositoryID: f.website.ID})
	f.store.AddBranch(f.website.ID, "ship")
	f.store.AddBranch(f.secret.ID, "ship")
	f.store.AddBranch(f.website.ID, "other")
	for _, repo := range []uuid.UUID{f.website.ID, f.secret.ID} {
		if _, err := f.service.Link(context.Background(), f.olivia, f.acme.ID, repo, "ship", issue.Number, ""); err != nil {
			t.Fatal(err)
		}
	}
	return f, issue
}

func TestOfBranch(t *testing.T) {
	f, issue := shipFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture) issues.Viewer
		repo   func(f *fixture) uuid.UUID
		branch string
		linked bool
		want   error
	}{
		{"the owner", func(f *fixture) issues.Viewer { return f.olivia }, func(f *fixture) uuid.UUID { return f.secret.ID }, "ship", true, nil},
		{"a member", func(f *fixture) issues.Viewer { return f.max }, func(f *fixture) uuid.UUID { return f.website.ID }, "ship", true, nil},
		{"an unlinked branch", func(f *fixture) issues.Viewer { return f.max }, func(f *fixture) uuid.UUID { return f.website.ID }, "other", false, nil},
		{"a guest reads no issues", func(f *fixture) issues.Viewer { return f.gwen }, func(f *fixture) uuid.UUID { return f.website.ID }, "ship", false,
			nil},
		{"a repository the viewer doesn't read", func(f *fixture) issues.Viewer { return f.max }, func(f *fixture) uuid.UUID { return f.secret.ID },
			"ship", false, nil},
		{"no such branch", func(f *fixture) issues.Viewer { return f.max }, func(f *fixture) uuid.UUID { return f.website.ID }, "nope", false, nil},
		{"the default branch", func(f *fixture) issues.Viewer { return f.max }, func(f *fixture) uuid.UUID { return f.website.ID }, "main", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links, err := f.service.OfBranch(ctx, tc.viewer(f), f.acme.ID, tc.repo(f), tc.branch)
			if failed(t, "OfBranch", err, tc.want) {
				return
			}
			if (len(links) == 1) != tc.linked || len(links) > 1 || (tc.linked && (links[0].Issue.ID != issue.ID || links[0].LinkOrigin != issues.LinkOriginHand)) {
				t.Fatalf("OfBranch = %+v, want linked %v", links, tc.linked)
			}
		})
	}
}

// TestOfBranchOrder checks that a branch lists the issues it fixes before those it is part of, each by number.
func TestOfBranchOrder(t *testing.T) {
	f, first := shipFixture(t)
	ctx := context.Background()
	second := f.create(t, f.olivia, issues.Input{Title: "Part of it"})
	third := f.create(t, f.olivia, issues.Input{Title: "Fix it too"})
	if _, err := f.service.Link(ctx, f.olivia, f.acme.ID, f.website.ID, "ship", second.Number, issues.VerbPartOf); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Link(ctx, f.olivia, f.acme.ID, f.website.ID, "ship", first.Number, issues.VerbPartOf); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Link(ctx, f.olivia, f.acme.ID, f.website.ID, "ship", third.Number, issues.VerbFixes); err != nil {
		t.Fatal(err)
	}
	links, err := f.service.OfBranch(ctx, f.olivia, f.acme.ID, f.website.ID, "ship")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range links {
		got = append(got, fmt.Sprintf("%s %d", l.Verb, l.Issue.Number))
	}
	want := []string{fmt.Sprintf("fixes %d", third.Number), fmt.Sprintf("part-of %d", first.Number), fmt.Sprintf("part-of %d", second.Number)}
	if !slices.Equal(got, want) {
		t.Fatalf("OfBranch = %v, want %v", got, want)
	}
}

func TestBranches(t *testing.T) {
	f, issue := shipFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture) issues.Viewer
		want   []string
		err    error
	}{
		{"the owner", func(f *fixture) issues.Viewer { return f.olivia }, []string{"secret/ship", "website/ship"}, nil},
		{"a member sees the repositories they read", func(f *fixture) issues.Viewer { return f.max }, []string{"website/ship"}, nil},
		{"a guest reads no issues", func(f *fixture) issues.Viewer { return f.gwen }, nil, auth.ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			branches, err := f.service.Branches(ctx, tc.viewer(f), f.acme.ID, issue.Number)
			if failed(t, "Branches", err, tc.err) {
				return
			}
			var got []string
			for _, b := range branches {
				got = append(got, b.Repository.Slug+"/"+b.Name)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Branches = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIssueShowsBranches(t *testing.T) {
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture) issues.Viewer
		// unlinked is whether the secret repository's branch was unlinked from the issue.
		unlinked bool
		// want are the branches the issue shows, each with its stage, and live the one it names as its live branch.
		want []string
		live string
	}{
		{"the owner sees them all, the one linked last first", func(f *fixture) issues.Viewer { return f.olivia }, false,
			[]string{"secret/ship active", "website/ship reviewed"}, "secret/ship"},
		{"a member sees those of the repositories they read", func(f *fixture) issues.Viewer { return f.max }, false,
			[]string{"website/ship reviewed"}, "website/ship"},
		{"an unlinked branch is gone", func(f *fixture) issues.Viewer { return f.olivia }, true,
			[]string{"website/ship reviewed"}, "website/ship"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, issue := shipFixture(t)
			ctx := context.Background()
			reviewBranches(f, f.website.ID)
			if tc.unlinked {
				if err := f.service.Unlink(ctx, f.olivia, f.acme.ID, f.secret.ID, "ship", issue.Number); err != nil {
					t.Fatal(err)
				}
			}
			for how, i := range readsOf(t, f, tc.viewer(f), issue.Number) {
				if stages := branchStages(i); !slices.Equal(stages, tc.want) || branchOf(i) != tc.live {
					t.Errorf("%s: the issue's branches = %v, live %q; want %v, live %q", how, stages, branchOf(i), tc.want, tc.live)
				}
			}
		})
	}
}

// reviewBranches marks a repository's live branches reviewed.
func reviewBranches(f *fixture, repositoryID uuid.UUID) {
	for id, b := range f.store.Live {
		if b.Repository.ID == repositoryID {
			f.store.Stages[id] = issues.StageReviewed
		}
	}
}

// readsOf are Acme's only issue as a viewer gets it and as they list it, by the read's name.
func readsOf(t *testing.T, f *fixture, viewer issues.Viewer, number int) map[string]issues.Issue {
	t.Helper()
	got, err := f.service.Get(context.Background(), viewer, f.acme.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.service.List(context.Background(), viewer, f.acme.ID, issues.ListRequest{})
	if err != nil || len(page.Issues) != 1 {
		t.Fatalf("List() = %+v, %v", page, err)
	}
	return map[string]issues.Issue{"Get": got, "List": page.Issues[0]}
}

// branchStages are the issue's branches, each as "repository/name stage".
func branchStages(i issues.Issue) []string {
	stages := make([]string, 0, len(i.Branches))
	for _, b := range i.Branches {
		stages = append(stages, b.Repository.Slug+"/"+b.Name+" "+string(b.Stage))
	}
	return stages
}

// TestCreateHidesBranches checks that the issue Create answers with shows the branch its name linked only to those who
// read the branch's repository.
func TestCreateHidesBranches(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture) issues.Viewer
		want   string
	}{
		{"the owner sees the branch named after it", func(f *fixture) issues.Viewer { return f.olivia }, "secret/acme-1-ship"},
		{"a member who doesn't read its repository sees none", func(f *fixture) issues.Viewer { return f.max }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.store.AddBranch(f.secret.ID, "acme-1-ship")
			created, err := f.service.Create(ctx, tc.viewer(f), f.acme.ID, issues.Input{Title: "Ship it", RepositoryID: f.website.ID})
			if err != nil {
				t.Fatal(err)
			}
			if branch := branchOf(created); branch != tc.want {
				t.Errorf("Create() = branch %q, want %q", branch, tc.want)
			}
			if got, err := f.service.Get(ctx, f.olivia, f.acme.ID, created.Number); err != nil || branchOf(got) != "secret/acme-1-ship" {
				t.Errorf("Olivia's Get() = branch %q, %v; want secret/acme-1-ship, linked", branchOf(got), err)
			}
			// Linked by its name, as the database links it.
			if linked, err := f.service.Branches(ctx, f.olivia, f.acme.ID, created.Number); err != nil || len(linked) != 1 ||
				linked[0].LinkOrigin != issues.LinkOriginName || linked[0].Verb != issues.VerbFixes {
				t.Errorf("Olivia's Branches() = %+v, %v; want acme-1-ship linked by name", linked, err)
			}
		})
	}
}

// branchOf is the issue's live branch as "repository/name", or "" for none.
func branchOf(i issues.Issue) string {
	b := i.LiveBranch()
	if b == nil {
		return ""
	}
	return b.Repository.Slug + "/" + b.Name
}

func TestLinkEventsHideRepositories(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	issue := f.create(t, f.olivia, issues.Input{Title: "Ship it", RepositoryID: f.website.ID})
	f.store.AddBranch(f.secret.ID, "ship")
	if _, err := f.service.Link(ctx, f.olivia, f.acme.ID, f.secret.ID, "ship", issue.Number, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture) issues.Viewer
		branch string
	}{
		{"the owner", func(f *fixture) issues.Viewer { return f.olivia }, "ship"},
		{"a member who doesn't read the repository", func(f *fixture) issues.Viewer { return f.max }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, err := f.service.Activity(ctx, tc.viewer(f), f.acme.ID, issue.Number)
			if err != nil {
				t.Fatal(err)
			}
			if b := events[1].Branch; b == nil || b.Name != tc.branch || b.RepositoryID != f.secret.ID {
				t.Fatalf("the link's branch = %+v, want %q", b, tc.branch)
			}
		})
	}
}

func kinds(events []issues.Event) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Kind)
	}
	return out
}

func TestOfArchivedBranch(t *testing.T) {
	f, issue := shipFixture(t)
	ctx := context.Background()
	archived := func(repoID uuid.UUID, name string, issueID uuid.UUID) uuid.UUID {
		b := f.store.AddBranch(repoID, name)
		delete(f.store.Live, b.ID)
		if issueID != uuid.Nil {
			b.Links = []issues.BranchLink{{IssueID: issueID, Verb: issues.VerbFixes, LinkOrigin: issues.LinkOriginName, VerbOrigin: issues.VerbOriginText}}
		}
		f.store.Archived[b.ID] = b
		return b.ID
	}
	shipped, secret := archived(f.website.ID, "shipped", issue.ID), archived(f.secret.ID, "shipped", issue.ID)
	stray := archived(f.website.ID, "stray", uuid.Nil)
	var live uuid.UUID
	for id, b := range f.store.Live {
		if b.Repository.ID == f.website.ID && b.Name == "ship" {
			live = id
		}
	}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		repoID uuid.UUID
		id     uuid.UUID
		linked bool
	}{
		{"the owner", f.olivia, f.secret.ID, secret, true},
		{"a member", f.max, f.website.ID, shipped, true},
		{"one that worked on no issue", f.max, f.website.ID, stray, false},
		{"a guest reads no issues", f.gwen, f.website.ID, shipped, false},
		{"a repository the viewer doesn't read", f.max, f.secret.ID, secret, false},
		{"another repository's", f.max, f.website.ID, secret, false},
		{"a live branch's ID", f.max, f.website.ID, live, false},
		{"an ID no branch has", f.max, f.website.ID, uuid.New(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links, err := f.service.OfArchivedBranch(ctx, tc.viewer, f.acme.ID, tc.repoID, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			if (len(links) == 1) != tc.linked || len(links) > 1 || (tc.linked && (links[0].Issue.ID != issue.ID || links[0].LinkOrigin != issues.LinkOriginName)) {
				t.Fatalf("OfArchivedBranch = %+v, want linked %v", links, tc.linked)
			}
		})
	}
}
