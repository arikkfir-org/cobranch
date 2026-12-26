package issues_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/repos"
)

// repository adds a repository of Acme's, on which v holds role.
func (f *fixture) repository(v issues.Viewer, slug string, role uuid.UUID) repos.Repository {
	r := repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Slug: slug, Name: slug}
	f.store.AddRepository(r)
	f.orgs.Grant(v.ID, role, auth.ScopeRepository, r.ID)
	return r
}

// member adds a Member of Acme named name, who holds role on website unless it is uuid.Nil.
func (f *fixture) member(name string, role uuid.UUID) issues.Viewer {
	v := user(name)
	f.orgs.AddUser(v.ID, name)
	f.orgs.AddMember(f.acme.ID, v.ID, auth.RoleMember)
	if role != uuid.Nil {
		f.orgs.Grant(v.ID, role, auth.ScopeRepository, f.website.ID)
	}
	return v
}

// TestRepositoryRoles checks what each built-in role lets its holder do with ACME-1, website's, with ACME-2, secret's,
// where they hold none, and with ACME-3, which belongs to no repository.
func TestRepositoryRoles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		role uuid.UUID
		// read, write, manage and elsewhere are the refusals of a read, a change and a deletion of ACME-1, and of a
		// read of the others.
		read, write, manage, elsewhere error
	}{
		{"a Member without a role on the repository", uuid.Nil, auth.ErrForbidden, auth.ErrForbidden, auth.ErrForbidden, auth.ErrForbidden},
		{"a Reader", auth.RoleReader, nil, auth.ErrForbidden, auth.ErrForbidden, issues.ErrNotFound},
		{"a Developer", auth.RoleDeveloper, nil, nil, auth.ErrForbidden, issues.ErrNotFound},
		{"a Maintainer", auth.RoleMaintainer, nil, nil, nil, issues.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t)
			for _, repoID := range []uuid.UUID{f.website.ID, f.secret.ID, f.website.ID} {
				f.create(t, f.olivia, issues.Input{Title: "Fix", RepositoryID: repoID})
			}
			f.displace(3)
			v := f.member("Dana", tc.role)
			_, err := f.service.Get(ctx, v, f.acme.ID, 1)
			failed(t, "Get(1)", err, tc.read)
			_, err = f.service.Update(ctx, v, f.acme.ID, 1, issues.Patch{Title: new("Fix it")})
			failed(t, "Update(1)", err, tc.write)
			_, err = f.service.Create(ctx, v, f.acme.ID, issues.Input{Title: "Another", RepositoryID: f.website.ID})
			failed(t, "Create()", err, tc.write)
			for _, number := range []int{2, 3} {
				_, err = f.service.Get(ctx, v, f.acme.ID, number)
				failed(t, "Get() of another repository's or of none", err, tc.elsewhere)
				if _, err = f.service.Update(ctx, v, f.acme.ID, number, issues.Patch{Title: new("Mine")}); err == nil {
					t.Errorf("Update(%d) = nil, want it refused", number)
				}
			}
			failed(t, "Delete(1)", f.service.Delete(ctx, v, f.acme.ID, 1, 0), tc.manage)
		})
	}
}

// TestMove moves ACME-1 from website, whose issues Max writes, to docs, where Max holds the case's role.
func TestMove(t *testing.T) {
	t.Parallel()
	invalid := func(code string) error { return &orgs.ValidationError{Code: code} }
	for _, tc := range []struct {
		name string
		role uuid.UUID
		// assignee is whom the issue is assigned to, and to whom the move assigns it; nil keeps them.
		assignee func(f *fixture) uuid.UUID
		to       func(f *fixture) uuid.UUID
		nowhere  bool
		want     error
	}{
		{name: "a repository whose issues they write", role: auth.RoleDeveloper},
		{name: "one whose issues they only read", role: auth.RoleReader, want: invalid("repository.invalid")},
		{name: "no repository", role: auth.RoleDeveloper, nowhere: true, want: invalid("repository.required")},
		{name: "one that its assignee reads", role: auth.RoleDeveloper, assignee: func(f *fixture) uuid.UUID { return f.olivia.ID }},
		{name: "one that its assignee doesn't read", role: auth.RoleDeveloper, assignee: func(f *fixture) uuid.UUID { return f.member("Dana", auth.RoleReader).ID },
			want: invalid("assignee.unreadable")},
		{name: "one that its assignee doesn't read, assigned to who does", role: auth.RoleDeveloper,
			assignee: func(f *fixture) uuid.UUID { return f.member("Dana", auth.RoleReader).ID }, to: func(f *fixture) uuid.UUID { return f.max.ID }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			docs := f.repository(f.max, "docs", tc.role)
			in := issues.Input{Title: "Fix"}
			if tc.assignee != nil {
				in.AssigneeID = tc.assignee(f)
			}
			f.create(t, f.max, in)
			p := issues.Patch{RepositoryID: &docs.ID}
			if tc.nowhere {
				p.RepositoryID = &uuid.Nil
			}
			if tc.to != nil {
				p.AssigneeID = new(tc.to(f))
			}
			got, err := f.service.Update(context.Background(), f.max, f.acme.ID, 1, p)
			if failed(t, "Update()", err, tc.want) {
				return
			}
			if got.Number != 1 || got.Repository == nil || got.Repository.ID != docs.ID {
				t.Errorf("Update() = %s in %+v, want ACME-1 in docs", got.Identifier(), got.Repository)
			}
		})
	}
}

// TestAssignReaders assigns ACME-1, website's, to people who may read it and to people who may not, and changes the
// title of an issue whose assignee has lost it since.
func TestAssignReaders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.create(t, f.max, issues.Input{Title: "Fix"})
	reader := f.member("Dana", auth.RoleReader)
	unreadable := &orgs.ValidationError{Code: "assignee.unreadable"}
	for _, tc := range []struct {
		name     string
		assignee issues.Viewer
		want     error
	}{
		{"who writes the repository's issues", f.max, nil},
		{"who reads every issue", f.tom, nil},
		{"a Member without a role on the repository", f.member("Lee", uuid.Nil), unreadable},
		{"who reads the repository but not its issues", f.gwen, unreadable},
		{"who reads the repository's issues", reader, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{AssigneeID: &tc.assignee.ID})
			failed(t, "Update()", err, tc.want)
			_, err = f.service.Create(ctx, f.max, f.acme.ID, issues.Input{Title: "New", AssigneeID: tc.assignee.ID, RepositoryID: f.website.ID})
			failed(t, "Create()", err, tc.want)
		})
	}
	f.orgs.Grants = slices.DeleteFunc(f.orgs.Grants, func(g orgstest.Grant) bool { return g.Principal == reader.ID && g.ScopeID == f.website.ID })
	if _, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{Title: new("Fix it")}); err != nil {
		t.Errorf("Update(the title) once its assignee may not read it = %v, want nil", err)
	}
}

// TestLabelsRead checks who lists Acme's labels: whoever reads any of its issues, whichever it is, but a visitor. Bug is
// on ACME-1, website's, and on ACME-2, secret's, and counts those the viewer reads.
func TestLabelsRead(t *testing.T) {
	t.Parallel()
	f, _ := publicFixture(t)
	bug := f.label(t, "Bug", issues.ColorRed)
	f.label(t, "Docs", issues.ColorGray)
	ctx := context.Background()
	for number := range 2 {
		if _, err := f.service.Update(ctx, f.olivia, f.acme.ID, number+1, issues.Patch{LabelIDs: &[]uuid.UUID{bug.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		count  int
		want   error
	}{
		{"an Owner", f.olivia, 2, nil},
		{"a Developer of website", f.max, 1, nil},
		{"a Reader of website", f.member("Dana", auth.RoleReader), 1, nil},
		{"a visitor", f.nia, 0, auth.ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list, err := f.service.Labels(ctx, tc.viewer, f.acme.ID)
			if !failed(t, "Labels()", err, tc.want) && (len(list) != 2 || list[0].Name != "Bug" || list[0].IssueCount != tc.count || list[1].Name != "Docs") {
				t.Errorf("Labels() = %+v, want Bug on %d issues, and Docs", list, tc.count)
			}
			label, err := f.service.Label(ctx, tc.viewer, f.acme.ID, bug.ID)
			if !failed(t, "Label()", err, tc.want) && label.IssueCount != tc.count {
				t.Errorf("Label() = %+v, want it on %d issues", label, tc.count)
			}
		})
	}
}

// TestUpdateLabelCounts checks that a changed label counts the issues its changer reads: Wes manages Acme's issues, and
// reads website's alone, then none.
func TestUpdateLabelCounts(t *testing.T) {
	t.Parallel()
	f, wes := writerFixture(t)
	bug := f.label(t, "Bug", issues.ColorRed)
	ctx := context.Background()
	for _, number := range []int{1, 3} {
		if _, err := f.service.Update(ctx, f.olivia, f.acme.ID, number, issues.Patch{LabelIDs: &[]uuid.UUID{bug.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	manager := orgs.Role{ID: uuid.New(), Name: "Manager", OrgID: f.acme.ID, Permissions: []string{orgs.PermView, issues.PermManage}}
	f.orgs.RoleList = append(f.orgs.RoleList, manager)
	f.orgs.Grant(wes.ID, manager.ID, auth.ScopeOrganization, f.acme.ID)
	check := func(viewer issues.Viewer, description string, want int) {
		t.Helper()
		label, err := f.service.UpdateLabel(ctx, viewer, f.acme.ID, bug.ID, issues.LabelPatch{Description: &description})
		if err != nil || label.Description != description || label.IssueCount != want {
			t.Errorf("UpdateLabel(%s) = %+v, %v; want it on %d issues", description, label, err, want)
		}
	}
	check(f.olivia, "Changed by who reads all", 2)
	check(wes, "Changed by who reads website's", 1)
	f.orgs.Grants = slices.DeleteFunc(f.orgs.Grants, func(g orgstest.Grant) bool { return g.Principal == wes.ID && g.ScopeID == f.website.ID })
	check(wes, "Changed by who reads none", 0)
}

// TestViewerPermissions checks what each viewer may do with the issues of at least one of Acme's repositories, of which
// website is public.
func TestViewerPermissions(t *testing.T) {
	t.Parallel()
	f, _ := publicFixture(t)
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		want   []string
	}{
		{"an Owner", f.olivia, []string{issues.PermRead, issues.PermWrite, issues.PermManage}},
		{"a Maintainer of website", f.member("Dana", auth.RoleMaintainer), []string{issues.PermRead, issues.PermWrite, issues.PermManage}},
		{"a Developer of website", f.max, []string{issues.PermRead, issues.PermWrite}},
		{"a Member without a role on a repository", f.member("Lee", uuid.Nil), []string{issues.PermRead}},
		{"a visitor", f.nia, []string{issues.PermRead}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.service.ViewerPermissions(context.Background(), tc.viewer, f.acme.ID)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("ViewerPermissions() = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
	private := newFixture(t)
	if got, err := private.service.ViewerPermissions(context.Background(), private.member("Lee", uuid.Nil), private.acme.ID); err != nil || len(got) != 0 {
		t.Errorf("ViewerPermissions() of a Member in an organization with no public repository = %v, %v, want none", got, err)
	}
}
