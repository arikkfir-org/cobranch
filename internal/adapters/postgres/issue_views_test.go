package postgres

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/issues"
)

// savedDefinition is the definition of the views that saveView saves, with every part set.
var savedDefinition = issues.Definition{Layout: issues.LayoutBoard, GroupBy: []issues.Property{issues.PropertyStatus, issues.PropertyAssignee},
	Sort: []issues.SortKey{{Property: issues.PropertyUpdated, Descending: true}, {Property: issues.PropertyTitle}},
	Filter: issues.Filter{Match: issues.MatchAny, Conditions: []issues.Condition{
		{Property: issues.PropertyAssignee, Operator: issues.OperatorIs, Values: []string{issues.ValueMe}},
		{Property: issues.PropertyText, Operator: issues.OperatorContains, Values: []string{"100% "}},
		{Property: issues.PropertyClosed, Operator: issues.OperatorIsNotSet}}},
	Properties: []issues.Property{issues.PropertyIdentifier, issues.PropertyBlockedBy}, GroupLayout: issues.GroupLayoutTree, EmptyGroupsShown: true}

func (f *issueFixture) saveView(t *testing.T, owner uuid.UUID, name string, shared bool) issues.View {
	t.Helper()
	v, err := f.is.CreateView(context.Background(), owner, f.acme.ID, issues.View{ID: uuid.Must(uuid.NewV7()), Name: name, Shared: shared,
		Definition: savedDefinition, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func viewNames(views []issues.View) []string {
	out := []string{}
	for _, v := range views {
		out = append(out, v.Name)
	}
	return out
}

func TestIssueViewStore(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	ours, mine := f.saveView(t, f.olivia, "Ours", true), f.saveView(t, f.olivia, "mine", false)
	if mine.Owner == nil || mine.Owner.ID != f.olivia || mine.Version != 1 || !reflect.DeepEqual(mine.Definition, savedDefinition) {
		t.Fatalf("CreateView() = %+v, want it kept as given, owned by Olivia", mine)
	}
	for who, want := range map[uuid.UUID][]string{f.olivia: {"mine", "Ours"}, f.max: {"Ours"}} {
		if got, err := f.is.Views(ctx, f.acme.ID, who); err != nil || !slices.Equal(viewNames(got), want) {
			t.Errorf("Views() = %v, %v; want %v", viewNames(got), err, want)
		}
	}
	for _, who := range []uuid.UUID{f.olivia, f.max} {
		if err := f.is.Pin(ctx, who, f.acme.ID, ours.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.is.Pin(ctx, f.max, f.acme.ID, ours.ID); err != nil {
		t.Fatalf("pinning again = %v, want nothing changed", err)
	}
	// Made personal, the view leaves Max's pins and stays on Olivia's.
	ours.Shared, ours.Name = false, "Now mine"
	changed, err := f.is.UpdateView(ctx, f.olivia, f.acme.ID, ours, 1)
	if err != nil || changed.Version != 2 || changed.Shared || changed.Name != "Now mine" || !changed.Pinned {
		t.Fatalf("UpdateView() = %+v, %v; want it personal at version 2, pinned", changed, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM issue_view_pins WHERE view_id = $1", ours.ID); n != 1 {
		t.Errorf("%d pins of the view made personal, want Olivia's alone", n)
	}
	if _, err := f.is.UpdateView(ctx, f.olivia, f.acme.ID, ours, 1); !errors.Is(err, issues.ErrViewChanged) {
		t.Errorf("UpdateView() from an old version = %v, want %v", err, issues.ErrViewChanged)
	}
	if err := f.is.DeleteView(ctx, f.olivia, f.acme.ID, ours.ID, 1); !errors.Is(err, issues.ErrViewChanged) {
		t.Errorf("DeleteView() from an old version = %v, want %v", err, issues.ErrViewChanged)
	}
	if err := f.is.DeleteView(ctx, f.olivia, f.acme.ID, ours.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.is.View(ctx, f.acme.ID, f.olivia, ours.ID); !errors.Is(err, issues.ErrViewNotFound) {
		t.Errorf("View() of a deleted view = %v, want %v", err, issues.ErrViewNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM issue_view_pins"); n != 0 {
		t.Errorf("%d pins after the view went, want none", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'issue_views' AND principal_id = $1", f.olivia); n == 0 {
		t.Error("no audit of Olivia's views")
	}
}

func TestStoredGroupLayout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		stored     string
		wantLayout issues.GroupLayout
		wantEmpty  bool
	}{
		{"saved before group layouts", `{"layout":"table","filter":{"match":"all"},"groupBy":["status"],"sort":[],"properties":[]}`, issues.GroupLayoutGrids, false},
		{"a tree", `{"layout":"table","groupLayout":"tree"}`, issues.GroupLayoutTree, false},
		{"separate grids that show empty groups", `{"layout":"table","groupLayout":"grids","emptyGroupsShown":true}`, issues.GroupLayoutGrids, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d, err := definitionOf([]byte(tc.stored))
			if err != nil || d.GroupLayout != tc.wantLayout || d.EmptyGroupsShown != tc.wantEmpty {
				t.Errorf("definitionOf() = %+v, %v; want group layout %s, empty groups shown %t", d, err, tc.wantLayout, tc.wantEmpty)
			}
		})
	}
}

func TestIssueViewStoreLimitsAndOwners(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	lee := uuid.New()
	exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Lee')", lee)
	personal, shared := f.saveView(t, lee, "Lee's", false), f.saveView(t, lee, "Shared by Lee", true)
	for range issues.MaxViews - 2 {
		f.saveView(t, lee, "More", false)
	}
	if _, err := f.is.CreateView(ctx, lee, f.acme.ID, issues.View{ID: uuid.New(), Name: "One too many", CreatedAt: now}); !errors.Is(err, issues.ErrTooManyViews) {
		t.Errorf("CreateView() past the limit = %v, want %v", err, issues.ErrTooManyViews)
	}
	// Once Lee is gone, nobody reads Lee's personal views, so they go. The shared one stays, with no owner.
	exec(ctx, t, f.pool, "DELETE FROM principals WHERE id = $1", lee)
	if _, err := f.is.View(ctx, f.acme.ID, f.olivia, personal.ID); !errors.Is(err, issues.ErrViewNotFound) {
		t.Errorf("View() of the personal view of someone deleted = %v, want %v", err, issues.ErrViewNotFound)
	}
	if got, err := f.is.View(ctx, f.acme.ID, f.olivia, shared.ID); err != nil || got.Owner != nil {
		t.Errorf("View() of the shared view of someone deleted = %+v, %v; want it with no owner", got, err)
	}
}
