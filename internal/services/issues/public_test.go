package issues_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// publicFixture is the fixture with Acme public and its website a public repository, where public access is
// allowed, and Rae a Guest who triages website's issues through a repository role of Acme's. Issue 1 is website's,
// 2 secret's and 3 without a repository; website's branch "fix" works on 1 and its branch "leak" on 2.
func publicFixture(t *testing.T) (*fixture, issues.Viewer) {
	t.Helper()
	f := newFixture(t)
	f.orgs.AllowPublicAccess(true)
	f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	rae := user("Rae")
	f.orgs.AddUser(rae.ID, rae.DisplayName)
	f.orgs.AddMember(f.acme.ID, rae.ID, auth.RoleGuest)
	triager := orgs.Role{ID: uuid.New(), Name: "Triager", OrgID: f.acme.ID, Permissions: []string{repos.PermRead, issues.PermRead}}
	f.orgs.RepositoryRoles = append(f.orgs.RepositoryRoles, triager)
	f.orgs.Grant(rae.ID, triager.ID, auth.ScopeRepository, f.website.ID)
	ctx := context.Background()
	for _, in := range []issues.Input{{Title: "Website's", RepositoryID: f.website.ID}, {Title: "Secret's", RepositoryID: f.secret.ID}, {Title: "Nobody's"}} {
		f.create(t, f.olivia, in)
	}
	f.displace(3)
	for branch, number := range map[string]int{"fix": 1, "leak": 2} {
		f.store.AddBranch(f.website.ID, branch)
		if _, err := f.service.Link(ctx, f.olivia, f.acme.ID, f.website.ID, branch, number, ""); err != nil {
			t.Fatal(err)
		}
	}
	return f, rae
}

// openIssuesOf asks for the open issues, kept to the repository repo names. A repo that names none asks for the issues
// about no repository, and no repo asks for every open issue.
func openIssuesOf(f *fixture, repo func(f *fixture) *uuid.UUID) issues.ListRequest {
	req := openIssues()
	if repo == nil {
		return req
	}
	if req.RepositoryID = repo(f); req.RepositoryID == nil {
		req.Filter.Conditions = append(req.Filter.Conditions, issues.Condition{Property: issues.PropertyRepository, Operator: issues.OperatorIsNotSet})
	}
	return req
}

func TestIssuesOfARepository(t *testing.T) {
	website := func(f *fixture) *uuid.UUID { return &f.website.ID }
	secret := func(f *fixture) *uuid.UUID { return &f.secret.ID }
	none := func(*fixture) *uuid.UUID { return nil }
	for _, tc := range []struct {
		name    string
		viewer  func(f *fixture, rae issues.Viewer) issues.Viewer
		repo    func(f *fixture) *uuid.UUID
		allowed bool
		numbers []int
		want    error
	}{
		{"a triager with issues.read at the organization lists every issue", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.tom }, nil, true,
			[]int{3, 2, 1}, nil},
		{"someone from elsewhere lists the public repository's", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.nia }, nil, true, []int{1}, nil},
		{"so does Anonymous", func(*fixture, issues.Viewer) issues.Viewer { return issues.Viewer{Principal: auth.Anonymous} }, nil, true, []int{1}, nil},
		{"a triager lists the repository's", func(_ *fixture, rae issues.Viewer) issues.Viewer { return rae }, nil, true, []int{1}, nil},
		{"filtered by that repository", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.nia }, website, true, []int{1}, nil},
		{"filtered by another", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.nia }, secret, true, nil, nil},
		{"filtered by none", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.nia }, none, true, nil, nil},
		{"a triager filtered by none", func(_ *fixture, rae issues.Viewer) issues.Viewer { return rae }, none, true, nil, nil},
		{"a guest who reads the repository lists its issues once it is public", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.gwen }, nil, true,
			[]int{1}, nil},
		{"but not before", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.gwen }, nil, false, nil, auth.ErrForbidden},
		{"someone from elsewhere while public access is forbidden", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.nia }, nil, false, nil,
			orgs.ErrNotFound},
		{"a triager while public access is forbidden", func(_ *fixture, rae issues.Viewer) issues.Viewer { return rae }, nil, false, []int{1}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rae := publicFixture(t)
			ctx := t.Context()
			f.orgs.AllowPublicAccess(tc.allowed)
			req := openIssuesOf(f, tc.repo)
			page, err := f.service.List(ctx, tc.viewer(f, rae), f.acme.ID, req)
			if failed(t, "List", err, tc.want) {
				return
			}
			if numbers := numbersOf(page.Issues); !slices.Equal(numbers, tc.numbers) {
				t.Fatalf("List = %v, want %v", numbers, tc.numbers)
			}
			groups, err := f.service.Groups(ctx, tc.viewer(f, rae), f.acme.ID, req)
			if err != nil || groups.Count != len(tc.numbers) {
				t.Fatalf("Groups = %+v, %v; want a count of %d", groups, err, len(tc.numbers))
			}
		})
	}
}

func TestReadingAPublicRepositorysIssue(t *testing.T) {
	ctx := context.Background()
	f, rae := publicFixture(t)
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		number int
		want   error
	}{
		{"someone from elsewhere reads the public repository's", f.nia, 1, nil},
		{"but not another repository's", f.nia, 2, issues.ErrNotFound},
		{"nor one attached to none", f.nia, 3, issues.ErrNotFound},
		{"a triager reads the repository's", rae, 1, nil},
		{"but not one attached to none", rae, 3, issues.ErrNotFound},
		{"a triager of every issue reads it", f.tom, 3, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issue, err := f.service.Get(ctx, tc.viewer, f.acme.ID, tc.number)
			if !failed(t, "Get", err, tc.want) && issue.Number != tc.number {
				t.Fatalf("Get = %d, want %d", issue.Number, tc.number)
			}
			_, err = f.service.Activity(ctx, tc.viewer, f.acme.ID, tc.number)
			failed(t, "Activity", err, tc.want)
			_, err = f.service.Branches(ctx, tc.viewer, f.acme.ID, tc.number)
			failed(t, "Branches", err, tc.want)
		})
	}
}

func TestPublicRepositorysBranchLinks(t *testing.T) {
	ctx := context.Background()
	f, rae := publicFixture(t)
	anyone := issues.Viewer{Principal: auth.Anonymous}
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		viewer issues.Viewer
		branch string
		linked int
	}{
		{"someone from elsewhere sees the issue a public branch works on", ctx, f.nia, "fix", 1},
		{"but not when it is another repository's", ctx, f.nia, "leak", 0},
		{"nor does a triager", ctx, rae, "leak", 0},
		{"a visitor sees the issue a public branch works on", auth.AsVisitor(ctx), anyone, "fix", 1},
		{"but not when it is another repository's", auth.AsVisitor(ctx), anyone, "leak", 0},
		{"a triager of every issue sees it", ctx, f.tom, "leak", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links, err := f.service.OfBranch(tc.ctx, tc.viewer, f.acme.ID, f.website.ID, tc.branch)
			if err != nil {
				t.Fatal(err)
			}
			if got := 0; len(links) == 1 {
				got = links[0].Issue.Number
				if got != tc.linked {
					t.Fatalf("OfBranch = %d, want %d", got, tc.linked)
				}
			} else if tc.linked != 0 || len(links) > 1 {
				t.Fatalf("OfBranch = %+v, want %d", links, tc.linked)
			}
		})
	}
}

func TestVisitorsChangeNoIssue(t *testing.T) {
	ctx := context.Background()
	f, _ := publicFixture(t)
	for _, tc := range []struct {
		name string
		call func() error
		want error
	}{
		{"create", func() error {
			_, err := f.service.Create(ctx, f.nia, f.acme.ID, issues.Input{Title: "Spam", RepositoryID: f.website.ID})
			return passed(err)
		}, auth.ErrForbidden},
		{"change one they read", func() error {
			_, err := f.service.Update(ctx, f.nia, f.acme.ID, 1, issues.Patch{Title: new("Spam")})
			return passed(err)
		}, auth.ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failed(t, tc.name, tc.call(), tc.want)
		})
	}
}

// passed is err, as an operation of the service answered it.
func passed(err error) error { return err }
