package issues_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// share has Olivia, an Owner, share the issue of number with v.
func (f *fixture) share(t *testing.T, number int, v issues.Viewer, role issues.Role) {
	t.Helper()
	if err := f.service.Share(context.Background(), f.olivia, f.acme.ID, number, v.ID, role); err != nil {
		t.Fatal(err)
	}
}

// TestOneIssue checks what someone given ACME-1 alone does with it, and that they learn nothing of ACME-2, in the same
// repository, or of the repository.
func TestOneIssue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		role issues.Role
		// write is the refusal of a change, and permissions what the issue says they hold.
		write       error
		permissions []string
	}{
		{issues.RoleReader, auth.ErrForbidden, []string{issues.PermRead}},
		{issues.RoleEditor, nil, []string{issues.PermRead, issues.PermWrite}},
	} {
		t.Run(string(tc.role), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t)
			f.create(t, f.olivia, issues.Input{Title: "Fix"})
			f.create(t, f.olivia, issues.Input{Title: "Hidden"})
			dana := f.member("Dana", uuid.Nil)
			f.share(t, 1, dana, tc.role)
			// Dana writes issues here, so what refuses them on ACME-2 is the issue, not a permission they hold nowhere.
			own := f.repository(dana, "own", auth.RoleDeveloper)

			got, err := f.service.Get(ctx, dana, f.acme.ID, 1)
			if err != nil || got.Repository != nil || !slices.Equal(got.ViewerPermissions, tc.permissions) {
				t.Errorf("Get(1) = %+v, %v, want it without its repository, with permissions %v", got, err, tc.permissions)
			}
			_, err = f.service.Get(ctx, dana, f.acme.ID, 2)
			failed(t, "Get(2)", err, issues.ErrNotFound)
			page, err := f.service.List(ctx, dana, f.acme.ID, issues.ListRequest{})
			if err != nil || len(page.Issues) != 1 || page.Issues[0].Number != 1 || !slices.Equal(page.Issues[0].ViewerPermissions, tc.permissions) {
				t.Errorf("List() = %+v, %v, want ACME-1 alone, with permissions %v", page.Issues, err, tc.permissions)
			}
			groups, err := f.service.Groups(ctx, dana, f.acme.ID, issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyRepository}})
			if err != nil || groups.Count != 1 || len(groups.Groups) != 1 || groups.Groups[0].Value != issues.ValueNone {
				t.Errorf("Groups() = %+v, %v, want one issue whose repository doesn't show", groups, err)
			}

			_, err = f.service.Update(ctx, dana, f.acme.ID, 1, issues.Patch{Title: new("Fix it")})
			failed(t, "Update(1)", err, tc.write)
			_, err = f.service.Update(ctx, dana, f.acme.ID, 1, issues.Patch{RepositoryID: &own.ID})
			failed(t, "Update(1) out of its repository", err, auth.ErrForbidden)
			_, err = f.service.Update(ctx, dana, f.acme.ID, 2, issues.Patch{Title: new("Mine")})
			failed(t, "Update(2)", err, issues.ErrNotFound)
			failed(t, "Delete(1)", f.service.Delete(ctx, dana, f.acme.ID, 1, 0), auth.ErrForbidden)
			failed(t, "Share(1)", f.service.Share(ctx, dana, f.acme.ID, 1, f.gwen.ID, issues.RoleReader), auth.ErrForbidden)
		})
	}
}

// TestOneIssueCreatesNone checks that writing one issue neither creates another nor shares a view, and that the
// organization says so.
func TestOneIssueCreatesNone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.create(t, f.olivia, issues.Input{Title: "Fix"})
	dana := f.member("Dana", uuid.Nil)
	f.share(t, 1, dana, issues.RoleEditor)
	permissions, err := f.service.ViewerPermissions(ctx, dana, f.acme.ID)
	if err != nil || !slices.Equal(permissions, []string{issues.PermRead}) {
		t.Errorf("ViewerPermissions() = %v, %v, want issues.read alone", permissions, err)
	}
	_, err = f.service.Create(ctx, dana, f.acme.ID, issues.Input{Title: "Another", RepositoryID: f.website.ID})
	failed(t, "Create()", err, auth.ErrForbidden)
	_, err = f.service.CreateView(ctx, dana, f.acme.ID, issues.ViewInput{Name: "Ours", Shared: true})
	failed(t, "CreateView(shared)", err, auth.ErrForbidden)
	view, err := f.service.CreateView(ctx, dana, f.acme.ID, issues.ViewInput{Name: "Mine"})
	failed(t, "CreateView(personal)", err, nil)
	_, err = f.service.UpdateView(ctx, dana, f.acme.ID, view.Key(), issues.ViewPatch{Shared: new(true)}, 0)
	failed(t, "UpdateView(shared)", err, auth.ErrForbidden)
}

// TestShareRefusals checks who shares ACME-1, website's, with whom, and as what.
func TestShareRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.create(t, f.olivia, issues.Input{Title: "Fix"})
	dana, mia, wes := f.member("Dana", uuid.Nil), f.member("Mia", auth.RoleMaintainer), f.member("Wes", uuid.Nil)
	manager := orgs.Role{ID: uuid.New(), Name: "Janitor", OrgID: f.acme.ID, Permissions: []string{issues.PermRead, issues.PermManage}}
	f.orgs.RepositoryRoles = append(f.orgs.RepositoryRoles, manager)
	f.orgs.Grant(wes.ID, manager.ID, auth.ScopeRepository, f.website.ID)
	agentID, keyID := uuid.New(), uuid.New()
	f.store.Agents[agentID] = f.acme.ID
	f.orgs.Keys[keyID] = orgs.APIKey{ID: keyID, OrgID: f.acme.ID, Name: "script"}
	invalid := &orgs.ValidationError{Code: "role.invalid"}
	for _, tc := range []struct {
		name      string
		viewer    issues.Viewer
		principal uuid.UUID
		role      issues.Role
		want      error
	}{
		{"an Owner, with a member", f.olivia, dana.ID, issues.RoleReader, nil},
		{"a Maintainer of its repository, with a member", mia, dana.ID, issues.RoleEditor, nil},
		{"an Owner, with an agent", f.olivia, agentID, issues.RoleEditor, nil},
		{"an Owner, with an API key", f.olivia, keyID, issues.RoleReader, nil},
		{"an Owner, with someone outside", f.olivia, f.nia.ID, issues.RoleReader, issues.ErrGranteeNotFound},
		{"an Owner, as a role issues don't have", f.olivia, dana.ID, "owner", invalid},
		{"a Developer of its repository", f.max, dana.ID, issues.RoleReader, auth.ErrForbidden},
		{"who doesn't read it", f.gwen, dana.ID, issues.RoleReader, auth.ErrForbidden},
		{"who manages it without writing it, as its reader", wes, dana.ID, issues.RoleReader, nil},
		{"who manages it without writing it, as its editor", wes, dana.ID, issues.RoleEditor, auth.ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failed(t, "Share()", f.service.Share(ctx, tc.viewer, f.acme.ID, 1, tc.principal, tc.role), tc.want)
		})
	}
	failed(t, "Share() of an issue that isn't there", f.service.Share(ctx, f.olivia, f.acme.ID, 9, dana.ID, issues.RoleReader), issues.ErrNotFound)
}

// TestUnshare shares ACME-1 with Dana twice, whose last role stands, and takes it back.
func TestUnshare(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.create(t, f.olivia, issues.Input{Title: "Fix"})
	dana := f.member("Dana", uuid.Nil)
	f.share(t, 1, dana, issues.RoleEditor)
	f.share(t, 1, dana, issues.RoleReader)
	for _, v := range []issues.Viewer{f.max, dana} {
		grants, err := f.service.Access(ctx, v, f.acme.ID, 1)
		if err != nil || len(grants) != 1 || grants[0].Principal.ID != dana.ID || grants[0].Principal.DisplayName != "Dana" || grants[0].Role != issues.RoleReader {
			t.Errorf("Access() for %s = %+v, %v, want Dana reading it", v.DisplayName, grants, err)
		}
	}
	failed(t, "Unshare() by a Developer", f.service.Unshare(ctx, f.max, f.acme.ID, 1, dana.ID), auth.ErrForbidden)
	failed(t, "Unshare()", f.service.Unshare(ctx, f.olivia, f.acme.ID, 1, dana.ID), nil)
	failed(t, "Unshare() again", f.service.Unshare(ctx, f.olivia, f.acme.ID, 1, dana.ID), issues.ErrGranteeNotFound)
	_, err := f.service.Get(ctx, dana, f.acme.ID, 1)
	failed(t, "Get()", err, auth.ErrForbidden)
}

// TestAccessHidden checks that whom an issue is shared with stays the organization's business: a visitor of a public
// repository reads its issue, and not who holds a role on it.
func TestAccessHidden(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, _ := publicFixture(t)
	if _, err := f.service.Get(ctx, f.nia, f.acme.ID, 1); err != nil {
		t.Fatal(err)
	}
	_, err := f.service.Access(ctx, f.nia, f.acme.ID, 1)
	failed(t, "Access() for a visitor", err, auth.ErrForbidden)
}

// sharedEpic is a fixture where ACME-1 is an epic that holds ACME-2, Delivered, and ACME-3, ACME-4 blocks ACME-3, and
// a member of no repository reads the issues of numbers alone.
func sharedEpic(t *testing.T, numbers []int) (*fixture, issues.Viewer) {
	t.Helper()
	f := newFixture(t)
	f.create(t, f.olivia, issues.Input{Title: "Launch", Kind: issues.KindEpic})
	f.create(t, f.olivia, issues.Input{Title: "Done", EpicNumber: 1, Status: issues.StatusDelivered})
	f.create(t, f.olivia, issues.Input{Title: "Next", EpicNumber: 1})
	f.create(t, f.olivia, issues.Input{Title: "First"})
	if _, err := f.service.Relate(context.Background(), f.olivia, f.acme.ID, 4, issues.RelationBlocks, 3); err != nil {
		t.Fatal(err)
	}
	dana := f.member("Dana", uuid.Nil)
	for _, number := range numbers {
		f.share(t, number, dana, issues.RoleReader)
	}
	return f, dana
}

// TestSharedEpicProgress checks that an epic's progress counts the issues its viewer reads one by one.
func TestSharedEpicProgress(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		shared   []int
		progress *issues.Progress
	}{
		{"the epic alone", []int{1}, nil},
		{"the epic and an issue in it", []int{1, 2}, &issues.Progress{IssueCount: 1, DeliveredCount: 1}},
		{"the epic and both issues", []int{1, 2, 3}, &issues.Progress{IssueCount: 2, DeliveredCount: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, dana := sharedEpic(t, tc.shared)
			epic, err := f.service.Get(context.Background(), dana, f.acme.ID, 1)
			if err != nil || !reflect.DeepEqual(epic.Progress, tc.progress) {
				t.Errorf("Get(1) = progress %+v, %v, want %+v", epic.Progress, err, tc.progress)
			}
		})
	}
}

// TestOneIssueRelated checks what someone who reads ACME-3 by itself sees around it.
func TestOneIssueRelated(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		shared        []int
		epic          bool
		blocked       []string
		relationCount int
	}{
		{"nothing around it", []int{3}, false, nil, 0},
		{"its epic", []int{1, 3}, true, nil, 0},
		{"what blocks it", []int{3, 4}, false, []string{"ACME-4"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f, dana := sharedEpic(t, tc.shared)
			issue, err := f.service.Get(ctx, dana, f.acme.ID, 3)
			if err != nil || (issue.Epic != nil) != tc.epic || !slices.Equal(issue.BlockedBy, tc.blocked) {
				t.Errorf("Get(3) = epic %+v, blocked by %v, %v, want epic %v, blocked by %v", issue.Epic, issue.BlockedBy, err, tc.epic, tc.blocked)
			}
			relations, err := f.service.Relations(ctx, dana, f.acme.ID, 3)
			if err != nil || len(relations) != tc.relationCount {
				t.Errorf("Relations(3) = %+v, %v, want %d", relations, err, tc.relationCount)
			}
		})
	}
}

// TestProgressCountsOnce checks that an issue counts once for someone who reads its repository and holds a role on it
// too.
func TestProgressCountsOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.create(t, f.olivia, issues.Input{Title: "Launch", Kind: issues.KindEpic})
	f.create(t, f.olivia, issues.Input{Title: "Next", EpicNumber: 1})
	f.share(t, 2, f.max, issues.RoleReader)
	epic, err := f.service.Get(context.Background(), f.max, f.acme.ID, 1)
	if err != nil || epic.Progress == nil || epic.Progress.IssueCount != 1 {
		t.Errorf("Get(1) = progress %+v, %v, want one issue", epic.Progress, err)
	}
}

// TestAssignShared assigns ACME-1, website's, to someone who reads that issue alone, and moves it to a repository they
// don't read, where the role on the issue still reaches it.
func TestAssignShared(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.create(t, f.olivia, issues.Input{Title: "Fix"})
	f.create(t, f.olivia, issues.Input{Title: "Other"})
	dana := f.member("Dana", uuid.Nil)
	f.share(t, 1, dana, issues.RoleReader)
	_, err := f.service.Update(ctx, f.olivia, f.acme.ID, 1, issues.Patch{AssigneeID: &dana.ID})
	failed(t, "Update(1)", err, nil)
	_, err = f.service.Update(ctx, f.olivia, f.acme.ID, 2, issues.Patch{AssigneeID: &dana.ID})
	failed(t, "Update(2)", err, &orgs.ValidationError{Code: "assignee.unreadable"})
	_, err = f.service.Update(ctx, f.olivia, f.acme.ID, 1, issues.Patch{RepositoryID: &f.secret.ID})
	failed(t, "Update(1) into secret", err, nil)
	_, err = f.service.Get(ctx, dana, f.acme.ID, 1)
	failed(t, "Get(1) in secret", err, nil)
}

// TestDeleteTakesGrants checks that a deleted issue leaves no role behind.
func TestDeleteTakesGrants(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.create(t, f.olivia, issues.Input{Title: "Fix"})
	f.share(t, 1, f.member("Dana", uuid.Nil), issues.RoleReader)
	if err := f.service.Delete(context.Background(), f.olivia, f.acme.ID, 1, 0); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(f.orgs.Grants, func(g orgstest.Grant) bool { return g.Scope == auth.ScopeIssue }) {
		t.Errorf("the grants are %+v, want none on an issue", f.orgs.Grants)
	}
}
