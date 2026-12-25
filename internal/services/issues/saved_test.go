package issues_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
)

// viewsFixture is newFixture with Lee, another Member of Acme, and website public, so that visitors read Acme.
func viewsFixture(t *testing.T) (*fixture, issues.Viewer) {
	t.Helper()
	f := newFixture(t)
	f.orgs.AllowPublicAccess(true)
	f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	lee := user("Lee")
	f.orgs.AddUser(lee.ID, lee.DisplayName)
	f.orgs.AddMember(f.acme.ID, lee.ID, auth.RoleMember)
	return f, lee
}

// issueReader adds someone whose own grants give issues.read alone, on website: they read no code of their own.
func (f *fixture) issueReader() issues.Viewer {
	ivy := user("Ivy")
	f.orgs.AddUser(ivy.ID, ivy.DisplayName)
	role := orgs.Role{ID: uuid.New(), Name: "Issue reader", OrgID: f.acme.ID, Permissions: []string{issues.PermRead}}
	f.orgs.RepositoryRoles = append(f.orgs.RepositoryRoles, role)
	f.orgs.Grant(ivy.ID, role.ID, auth.ScopeRepository, f.website.ID)
	return ivy
}

func (f *fixture) saveView(ctx context.Context, t *testing.T, v issues.Viewer, name string, shared bool) issues.View {
	t.Helper()
	view, err := f.service.CreateView(ctx, v, f.acme.ID, issues.ViewInput{Name: name, Shared: shared})
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func TestCreateView(t *testing.T) {
	ctx := context.Background()
	board := issues.Definition{Layout: issues.LayoutBoard}
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture) issues.Viewer
		visits bool
		in     issues.ViewInput
		want   error
	}{
		{"a member's personal view", func(f *fixture) issues.Viewer { return f.max }, false, issues.ViewInput{Name: " Mine "}, nil},
		{"a member's shared view", func(f *fixture) issues.Viewer { return f.max }, false, issues.ViewInput{Name: "Ours", Shared: true}, nil},
		{"a board", func(f *fixture) issues.Viewer { return f.max }, false, issues.ViewInput{Name: "Board", Definition: board}, nil},
		{"a guest who reads the public repository's issues", func(f *fixture) issues.Viewer { return f.gwen }, false, issues.ViewInput{Name: "Mine"}, nil},
		{"someone who reads one repository's issues and no code", (*fixture).issueReader, false, issues.ViewInput{Name: "Mine"}, nil},
		{"a guest's shared view", func(f *fixture) issues.Viewer { return f.gwen }, false, issues.ViewInput{Name: "Ours", Shared: true}, auth.ErrForbidden},
		{"a visitor's view", func(f *fixture) issues.Viewer { return f.nia }, true, issues.ViewInput{Name: "Mine"}, auth.ErrForbidden},
		{"an outsider's, though the request isn't marked as a visitor's", func(f *fixture) issues.Viewer { return f.nia }, false, issues.ViewInput{Name: "Mine"},
			auth.ErrForbidden},
		{"Anonymous's view", func(*fixture) issues.Viewer { return issues.Viewer{Principal: auth.Anonymous} }, false, issues.ViewInput{Name: "Mine"},
			auth.ErrForbidden},
		{"no name", func(f *fixture) issues.Viewer { return f.max }, false, issues.ViewInput{Name: " "}, &orgs.ValidationError{Code: "name.invalid"}},
		{"a layout that isn't", func(f *fixture) issues.Viewer { return f.max }, false,
			issues.ViewInput{Name: "x", Definition: issues.Definition{Layout: "list"}}, &orgs.ValidationError{Code: "layout.invalid"}},
		{"a board whose columns come from the creator", func(f *fixture) issues.Viewer { return f.max }, false,
			issues.ViewInput{Name: "x", Definition: issues.Definition{Layout: issues.LayoutBoard, GroupBy: []issues.Property{issues.PropertyCreator}}},
			&orgs.ValidationError{Code: "group_by.invalid"}},
		{"a group layout that isn't", func(f *fixture) issues.Viewer { return f.max }, false,
			issues.ViewInput{Name: "x", Definition: issues.Definition{GroupLayout: "columns"}}, &orgs.ValidationError{Code: "group_layout.invalid"}},
		{"a property shown twice", func(f *fixture) issues.Viewer { return f.max }, false,
			issues.ViewInput{Name: "x", Definition: issues.Definition{Properties: []issues.Property{issues.PropertyStatus, issues.PropertyStatus}}},
			&orgs.ValidationError{Code: "properties.invalid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := viewsFixture(t)
			v := tc.viewer(f)
			asked := ctx
			if tc.visits {
				asked = auth.AsVisitor(ctx)
			}
			view, err := f.service.CreateView(asked, v, f.acme.ID, tc.in)
			if failed(t, "CreateView", err, tc.want) {
				return
			}
			got, err := f.service.View(ctx, v, f.acme.ID, view.Key())
			if err != nil || got.Name != view.Name || got.Shared != tc.in.Shared || got.Owner == nil || got.Owner.ID != v.ID || got.Version != 1 {
				t.Fatalf("View() = %+v, %v; want the view saved, owned by %s", got, err, v.DisplayName)
			}
			if got.Definition.Layout == "" || len(got.Definition.Properties) == 0 || got.Definition.GroupLayout != issues.GroupLayoutGrids ||
				(got.Definition.Layout == issues.LayoutBoard && len(got.Definition.GroupBy) == 0) {
				t.Errorf("the view's definition = %+v, want the defaults filled in", got.Definition)
			}
		})
	}
}

func TestViewsRead(t *testing.T) {
	f, lee := viewsFixture(t)
	ctx := context.Background()
	shared, personal := f.saveView(ctx, t, f.max, "Ours", true), f.saveView(ctx, t, f.max, "max's", false)
	names := func(views []issues.View) []string {
		out := []string{}
		for _, v := range views {
			out = append(out, v.Name)
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		ctx    context.Context
		want   []string
	}{
		{"the owner reads both", f.max, ctx, []string{"All issues", "Board", "My issues", "Epics", "max's", "Ours"}},
		{"another member reads the shared one", lee, ctx, []string{"All issues", "Board", "My issues", "Epics", "Ours"}},
		{"someone who reads one repository's issues and no code reads the shared one", f.issueReader(), ctx, []string{"All issues", "Board", "My issues", "Epics", "Ours"}},
		{"an outsider reads the built-in views alone", f.nia, ctx, []string{"All issues", "Board", "My issues", "Epics"}},
		{"a visitor reads the built-in views alone", f.max, auth.AsVisitor(ctx), []string{"All issues", "Board", "My issues", "Epics"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			views, err := f.service.Views(tc.ctx, tc.viewer, f.acme.ID)
			if err != nil || !slices.Equal(names(views), tc.want) {
				t.Errorf("Views() = %v, %v; want %v", names(views), err, tc.want)
			}
		})
	}
	if _, err := f.service.View(ctx, lee, f.acme.ID, personal.Key()); err != issues.ErrViewNotFound {
		t.Errorf("another member's View(personal) = %v, want %v", err, issues.ErrViewNotFound)
	}
	if _, err := f.service.List(ctx, lee, f.acme.ID, issues.ListRequest{View: personal.Key()}); err != issues.ErrViewNotFound {
		t.Errorf("another member's List(personal) = %v, want %v", err, issues.ErrViewNotFound)
	}
	if _, err := f.service.List(ctx, lee, f.acme.ID, issues.ListRequest{View: shared.Key()}); err != nil {
		t.Errorf("another member's List(shared) = %v", err)
	}
}

func TestUpdateView(t *testing.T) {
	ctx := context.Background()
	rename := func(name string) issues.ViewPatch { return issues.ViewPatch{Name: &name} }
	share := func(shared bool) issues.ViewPatch { return issues.ViewPatch{Shared: &shared} }
	for _, tc := range []struct {
		name    string
		shared  bool
		viewer  func(f *fixture, lee issues.Viewer) issues.Viewer
		key     func(view issues.View) string
		patch   issues.ViewPatch
		version int64
		want    error
	}{
		{"the owner renames a personal view", false, func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, issues.View.Key, rename("New"), 1, nil},
		{"the owner shares it", false, func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, issues.View.Key, share(true), 1, nil},
		{"the owner of a shared view", true, func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, issues.View.Key, rename("New"), 1, nil},
		{"a manager changes someone's shared view", true, func(f *fixture, _ issues.Viewer) issues.Viewer { return f.olivia }, issues.View.Key, rename("New"), 1,
			nil},
		{"another member may not", true, func(_ *fixture, lee issues.Viewer) issues.Viewer { return lee }, issues.View.Key, rename("New"), 1,
			auth.ErrForbidden},
		{"nor see a personal one", false, func(_ *fixture, lee issues.Viewer) issues.Viewer { return lee }, issues.View.Key, rename("New"), 1,
			issues.ErrViewNotFound},
		{"from any version", false, func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, issues.View.Key, rename("New"), 0, nil},
		{"from an older version", false, func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, issues.View.Key, rename("New"), 2,
			issues.ErrViewChanged},
		{"a built-in view", false, func(f *fixture, _ issues.Viewer) issues.Viewer { return f.olivia }, func(issues.View) string { return "all" },
			rename("New"), 1, issues.ErrBuiltInView},
		{"an invalid definition", false, func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, issues.View.Key,
			issues.ViewPatch{Sort: &[]issues.SortKey{{Property: issues.PropertyText}}}, 1, &orgs.ValidationError{Code: "sort.invalid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, lee := viewsFixture(t)
			view := f.saveView(ctx, t, f.max, "Old", tc.shared)
			got, err := f.service.UpdateView(ctx, tc.viewer(f, lee), f.acme.ID, tc.key(view), tc.patch, tc.version)
			if failed(t, "UpdateView", err, tc.want) {
				return
			}
			if got.Version != 2 || (tc.patch.Name != nil && got.Name != *tc.patch.Name) || (tc.patch.Shared != nil && got.Shared != *tc.patch.Shared) {
				t.Errorf("UpdateView() = %+v, want the change at version 2", got)
			}
			if err := f.service.DeleteView(ctx, tc.viewer(f, lee), f.acme.ID, tc.key(view), got.Version); err != nil {
				t.Errorf("DeleteView() = %v", err)
			}
			if _, err := f.service.View(ctx, f.max, f.acme.ID, view.Key()); err != issues.ErrViewNotFound {
				t.Errorf("View() after DeleteView() = %v, want %v", err, issues.ErrViewNotFound)
			}
		})
	}
}

func TestUpdateViewSharing(t *testing.T) {
	ctx := context.Background()
	f, _ := viewsFixture(t)
	ownerless, err := f.store.CreateView(ctx, uuid.New(), f.acme.ID, issues.View{ID: uuid.New(), Name: "Left behind", Shared: true, Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		view   issues.View
		shared bool
		want   error
	}{
		{"a guest shares their own", f.gwen, f.saveView(ctx, t, f.gwen, "Gwen's", false), true, auth.ErrForbidden},
		{"a manager makes someone else's personal", f.olivia, f.saveView(ctx, t, f.max, "Ours", true), false, nil},
		{"a manager makes one with no owner personal", f.olivia, ownerless, false, &orgs.ValidationError{Code: "shared.invalid"}},
		{"a manager keeps one with no owner shared", f.olivia, ownerless, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.service.UpdateView(ctx, tc.viewer, f.acme.ID, tc.view.Key(), issues.ViewPatch{Shared: &tc.shared}, 1)
			if !failed(t, "UpdateView", err, tc.want) && got.Shared != tc.shared {
				t.Errorf("UpdateView() = %+v, want it shared %t", got, tc.shared)
			}
		})
	}
}

func TestUpdateViewParts(t *testing.T) {
	ctx := context.Background()
	f, _ := viewsFixture(t)
	filter := issues.Filter{Match: issues.MatchAll, Conditions: []issues.Condition{{Property: issues.PropertyStatus, Operator: issues.OperatorAnyOf, Values: []string{"todo"}}}}
	view, err := f.service.CreateView(ctx, f.max, f.acme.ID, issues.ViewInput{Name: "Todo", Definition: issues.Definition{Filter: filter,
		GroupBy: []issues.Property{issues.PropertyAssignee}}})
	if err != nil {
		t.Fatal(err)
	}
	sort := []issues.SortKey{{Property: issues.PropertyPriority}}
	for _, tc := range []struct {
		name  string
		patch issues.ViewPatch
		check func(d issues.Definition) bool
	}{
		{"a new sort keeps the filter and the grouping", issues.ViewPatch{Sort: &sort}, func(d issues.Definition) bool {
			return len(d.Sort) == 1 && len(d.Filter.Conditions) == 1 && len(d.GroupBy) == 1
		}},
		{"an empty grouping groups by nothing", issues.ViewPatch{GroupBy: &[]issues.Property{}}, func(d issues.Definition) bool {
			return len(d.GroupBy) == 0 && len(d.Sort) == 1 && len(d.Filter.Conditions) == 1
		}},
		{"a tree that shows empty groups keeps the rest", issues.ViewPatch{GroupLayout: new(issues.GroupLayoutTree), EmptyGroupsShown: new(true)},
			func(d issues.Definition) bool {
				return d.GroupLayout == issues.GroupLayoutTree && d.EmptyGroupsShown && len(d.Sort) == 1 && len(d.Filter.Conditions) == 1
			}},
		{"a new sort keeps the tree", issues.ViewPatch{Sort: &sort}, func(d issues.Definition) bool {
			return d.GroupLayout == issues.GroupLayoutTree && d.EmptyGroupsShown
		}},
		{"a board groups by status", issues.ViewPatch{Layout: new(issues.LayoutBoard)}, func(d issues.Definition) bool {
			return d.Layout == issues.LayoutBoard && len(d.GroupBy) == 1 && d.GroupBy[0] == issues.PropertyStatus
		}},
	} {
		got, err := f.service.UpdateView(ctx, f.max, f.acme.ID, view.Key(), tc.patch, view.Version)
		if err != nil {
			t.Fatalf("%s: UpdateView() = %v", tc.name, err)
		}
		if !tc.check(got.Definition) {
			t.Errorf("%s: UpdateView() = %+v", tc.name, got.Definition)
		}
		view = got
	}
}

func TestPins(t *testing.T) {
	f, lee := viewsFixture(t)
	ctx := context.Background()
	view := f.saveView(ctx, t, f.max, "Ours", true)
	pinned := func(v issues.Viewer) bool {
		got, err := f.service.View(ctx, v, f.acme.ID, view.Key())
		return err == nil && got.Pinned
	}
	if got, err := f.service.Pin(ctx, lee, f.acme.ID, view.Key()); err != nil || !got.Pinned || !pinned(lee) || pinned(f.max) {
		t.Fatalf("Lee's Pin() = %+v, %v; want it pinned for Lee alone", got, err)
	}
	if _, err := f.service.Pin(ctx, f.max, f.acme.ID, view.Key()); err != nil {
		t.Fatal(err)
	}
	personal := false
	if _, err := f.service.UpdateView(ctx, f.max, f.acme.ID, view.Key(), issues.ViewPatch{Shared: &personal}, 1); err != nil {
		t.Fatal(err)
	}
	if !pinned(f.max) || pinned(lee) {
		t.Errorf("once personal, the view is pinned for Max %t and for Lee %t; want Max alone", pinned(f.max), pinned(lee))
	}
	if err := f.service.Unpin(ctx, f.max, f.acme.ID, view.Key()); err != nil || pinned(f.max) {
		t.Errorf("Unpin() = %v; want the view unpinned", err)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		key  string
		want error
	}{
		{"a built-in view", ctx, "board", issues.ErrBuiltInView},
		{"a view that isn't", ctx, uuid.NewString(), issues.ErrViewNotFound},
		{"a visitor's", auth.AsVisitor(ctx), view.Key(), auth.ErrForbidden},
	} {
		if _, err := f.service.Pin(tc.ctx, f.max, f.acme.ID, tc.key); !errors.Is(err, tc.want) {
			t.Errorf("%s: Pin() = %v, want %v", tc.name, err, tc.want)
		}
	}
}
