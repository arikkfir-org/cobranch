package issues_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// relations is how the issue numbered number names its relations for v, such as "blocks ACME-2".
func (f *fixture) relations(t *testing.T, v issues.Viewer, number int) []string {
	t.Helper()
	list, err := f.service.Relations(context.Background(), v, f.acme.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range list {
		out = append(out, string(r.Kind)+" "+r.Issue.Identifier())
	}
	return out
}

// status is the issue numbered number's status, and whether it is closed.
func (f *fixture) status(t *testing.T, number int) string {
	t.Helper()
	issue, err := f.service.Get(context.Background(), f.olivia, f.acme.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	return string(issue.Status) + map[bool]string{true: " closed"}[issue.ClosedAt != nil]
}

// relationError is the code of err's *issues.RelationError, and "" for another error.
func relationError(err error) string {
	var rerr *issues.RelationError
	if errors.As(err, &rerr) {
		return rerr.Code
	}
	return ""
}

// writerFixture is the fixture with issues 1 and 2 of website and 3 of secret, and Wes, who changes Acme's issues but
// reads website's alone.
func writerFixture(t *testing.T) (*fixture, issues.Viewer) {
	t.Helper()
	f := newFixture(t)
	wes := user("Wes")
	f.orgs.AddUser(wes.ID, wes.DisplayName)
	f.orgs.AddMember(f.acme.ID, wes.ID, auth.RoleGuest)
	writer := orgs.Role{ID: uuid.New(), Name: "Writer", OrgID: f.acme.ID, Permissions: []string{orgs.PermView, issues.PermWrite}}
	f.orgs.RoleList = append(f.orgs.RoleList, writer)
	f.orgs.Grant(wes.ID, writer.ID, auth.ScopeOrganization, f.acme.ID)
	triager := orgs.Role{ID: uuid.New(), Name: "Triager", OrgID: f.acme.ID, Permissions: []string{repos.PermRead, issues.PermRead}}
	f.orgs.RepositoryRoles = append(f.orgs.RepositoryRoles, triager)
	f.orgs.Grant(wes.ID, triager.ID, auth.ScopeRepository, f.website.ID)
	for _, in := range []issues.Input{{Title: "One", RepositoryID: f.website.ID}, {Title: "Two", RepositoryID: f.website.ID}, {Title: "Three", RepositoryID: f.secret.ID}} {
		f.create(t, f.olivia, in)
	}
	return f, wes
}

func TestRelate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture, wes issues.Viewer) issues.Viewer
		number int
		kind   issues.RelationKind
		other  int
		want   error
		// one and two are how issues 1 and 2 name their relations after it.
		one, two []string
	}{
		{"a member relates two issues", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, 1, issues.RelationRelated, 2, nil,
			[]string{"related ACME-2"}, []string{"related ACME-1"}},
		{"one blocks the other", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, 1, issues.RelationBlocks, 2, nil,
			[]string{"blocks ACME-2"}, []string{"blocked_by ACME-1"}},
		{"one is blocked by the other", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, 1, issues.RelationBlockedBy, 2, nil,
			[]string{"blocked_by ACME-2"}, []string{"blocks ACME-1"}},
		{"a writer who reads both issues", func(_ *fixture, wes issues.Viewer) issues.Viewer { return wes }, 2, issues.RelationRelated, 1, nil,
			[]string{"related ACME-2"}, []string{"related ACME-1"}},
		{"a writer who doesn't read the other issue", func(_ *fixture, wes issues.Viewer) issues.Viewer { return wes }, 1, issues.RelationRelated, 3,
			issues.ErrNotFound, nil, nil},
		{"an issue that isn't there", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, 1, issues.RelationRelated, 9, issues.ErrNotFound, nil, nil},
		{"the issue itself", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, 1, issues.RelationRelated, 1, &orgs.ValidationError{}, nil, nil},
		{"a relation that isn't one", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.max }, 1, "fixes", 2, &orgs.ValidationError{}, nil, nil},
		{"a guest", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.gwen }, 1, issues.RelationRelated, 2, auth.ErrForbidden, nil, nil},
		{"no member", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.nia }, 1, issues.RelationRelated, 2, orgs.ErrNotFound, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, wes := writerFixture(t)
			rel, err := f.service.Relate(ctx, tc.viewer(f, wes), f.acme.ID, tc.number, tc.kind, tc.other)
			if failed(t, "Relate()", err, tc.want) {
				return
			}
			if rel.Kind != tc.kind || rel.Issue.Number != tc.other || rel.CreatedBy == nil || rel.CreatedBy.ID != tc.viewer(f, wes).ID {
				t.Errorf("Relate() = %+v, want %s ACME-%d by its viewer", rel, tc.kind, tc.other)
			}
			if one, two := f.relations(t, f.olivia, 1), f.relations(t, f.olivia, 2); !slices.Equal(one, tc.one) || !slices.Equal(two, tc.two) {
				t.Errorf("relations of 1 and 2 = %v and %v, want %v and %v", one, two, tc.one, tc.two)
			}
			if a, b := f.status(t, 1), f.status(t, 2); a != "backlog" || b != "backlog" {
				t.Errorf("statuses = %s and %s, want both backlog", a, b)
			}
		})
	}
}

func TestRelateAgain(t *testing.T) {
	ctx := context.Background()
	f, _ := writerFixture(t)
	if _, err := f.service.Relate(ctx, f.max, f.acme.ID, 1, issues.RelationBlocks, 2); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		number int
		kind   issues.RelationKind
		other  int
		code   string
	}{
		{"the same relation", 1, issues.RelationBlocks, 2, ""},
		{"the same relation from the other issue", 2, issues.RelationBlockedBy, 1, ""},
		{"another relation", 1, issues.RelationRelated, 2, "relation.exists"},
		{"the other way around", 2, issues.RelationBlocks, 1, "relation.exists"},
	} {
		_, err := f.service.Relate(ctx, f.max, f.acme.ID, tc.number, tc.kind, tc.other)
		if code := relationError(err); code != tc.code || code == "" && err != nil {
			t.Errorf("%s: Relate() = %v, want code %q", tc.name, err, tc.code)
		}
	}
	if got := f.relations(t, f.max, 1); !slices.Equal(got, []string{"blocks ACME-2"}) {
		t.Errorf("relations = %v, want blocks ACME-2 alone", got)
	}
	_, err := f.service.Relate(ctx, f.max, f.acme.ID, 1, issues.RelationRelated, 2)
	if err == nil || !strings.Contains(err.Error(), "ACME-1 already blocks ACME-2") {
		t.Errorf("Relate() = %v, want it to name the relation the issues have", err)
	}
	// Removing it twice removes it once.
	for range 2 {
		if err := f.service.Unrelate(ctx, f.max, f.acme.ID, 2, issues.RelationBlockedBy, 1); err != nil {
			t.Errorf("Unrelate() = %v", err)
		}
	}
	if got := f.relations(t, f.max, 1); len(got) != 0 {
		t.Errorf("relations after Unrelate() = %v, want none", got)
	}
	if got := kinds(activity(t, f, 1)); !slices.Equal(got, []string{"issue.created", "issue.relation_added", "issue.relation_removed"}) {
		t.Errorf("activity = %v, want one relation added and removed", got)
	}
}

// TestUnrelateRelated removes a related relation, which has no direction, from either issue, whichever issue added it.
// Both issues' activity says it was removed, and so does the other issue's when one of them is deleted.
func TestUnrelateRelated(t *testing.T) {
	for _, tc := range []struct {
		name         string
		adder, other int
		// removedBy is the issue that removes the relation, or that is deleted when deletes is set.
		removedBy int
		deletes   bool
	}{
		{"removed by the issue that added it", 1, 2, 1, false},
		{"removed by the other issue", 1, 2, 2, false},
		{"removed by the other issue, added the other way", 2, 1, 1, false},
		{"the issue that added it is deleted", 1, 2, 1, true},
		{"the other issue is deleted", 1, 2, 2, true},
		{"the other issue is deleted, added the other way", 2, 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, _ := writerFixture(t)
			if _, err := f.service.Relate(ctx, f.max, f.acme.ID, tc.adder, issues.RelationRelated, tc.other); err != nil {
				t.Fatal(err)
			}
			remove := map[bool]func(context.Context, *fixture, int) error{false: unrelated, true: deleted}[tc.deletes]
			if err := remove(ctx, f, tc.removedBy); err != nil {
				t.Fatal(err)
			}
			for _, number := range []int{1, 2} {
				if !tc.deletes || number != tc.removedBy {
					unrelatedIssue(t, f, number)
				}
			}
		})
	}
}

// unrelated removes the related relation of the issue numbered number, which issue 1 or 2 is, to the other one.
func unrelated(ctx context.Context, f *fixture, number int) error {
	if err := f.service.Unrelate(ctx, f.max, f.acme.ID, number, issues.RelationRelated, 3-number); err != nil {
		return fmt.Errorf("removing the relation: %w", err)
	}
	return nil
}

// deleted deletes the issue numbered number.
func deleted(ctx context.Context, f *fixture, number int) error {
	if err := f.service.Delete(ctx, f.olivia, f.acme.ID, number, 0); err != nil {
		return fmt.Errorf("deleting the issue: %w", err)
	}
	return nil
}

// unrelatedIssue checks that the issue numbered number has no relation, and that its activity says one was added and
// removed.
func unrelatedIssue(t *testing.T, f *fixture, number int) {
	t.Helper()
	if got := f.relations(t, f.max, number); len(got) != 0 {
		t.Errorf("relations of %d = %v, want none", number, got)
	}
	if got := kinds(activity(t, f, number)); !slices.Equal(got, []string{"issue.created", "issue.relation_added", "issue.relation_removed"}) {
		t.Errorf("activity of %d = %v, want the relation added and removed", number, got)
	}
}

// activity is the activity of the issue numbered number, as Olivia reads it.
func activity(t *testing.T, f *fixture, number int) []issues.Event {
	t.Helper()
	events, err := f.service.Activity(context.Background(), f.olivia, f.acme.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestDuplicate(t *testing.T) {
	ctx := context.Background()
	f, _ := writerFixture(t)
	f.create(t, f.olivia, issues.Input{Title: "Four", Status: issues.StatusInProgress})
	// 1 duplicates 2, and 4 is another issue.
	if _, err := f.service.Relate(ctx, f.max, f.acme.ID, 2, issues.RelationDuplicatedBy, 1); err != nil {
		t.Fatal(err)
	}
	if got := f.status(t, 1); got != "duplicate closed" {
		t.Fatalf("status of the duplicate = %s, want duplicate closed", got)
	}
	if got := kinds(activity(t, f, 1)); !slices.Equal(got, []string{"issue.created", "issue.relation_added", "issue.changed"}) {
		t.Errorf("the duplicate's activity = %v, want the relation and then the status", got)
	}
	for _, tc := range []struct {
		name   string
		number int
		other  int
		code   string
		says   string
	}{
		{"a duplicate of a duplicate", 4, 1, "relation.duplicate_of_duplicate", "ACME-1 is a duplicate itself, of ACME-2"},
		{"a second original", 1, 4, "relation.already_duplicate", "ACME-1 already duplicates ACME-2"},
		{"an original becoming a duplicate", 2, 4, "relation.has_duplicates", "other issues duplicate it: ACME-1"},
	} {
		_, err := f.service.Relate(ctx, f.max, f.acme.ID, tc.number, issues.RelationDuplicates, tc.other)
		if relationError(err) != tc.code || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: Relate() = %v, want %s saying %q", tc.name, err, tc.code, tc.says)
		}
	}
	if got := f.status(t, 4); got != "in_progress" {
		t.Errorf("status of the issue a refusal named = %s, want in_progress", got)
	}
	_, err := f.service.Update(ctx, f.max, f.acme.ID, 4, issues.Patch{Status: new(issues.StatusDuplicate)})
	if !errors.Is(err, issues.ErrSetDuplicate) {
		t.Errorf("Update() to Duplicate = %v, want %v", err, issues.ErrSetDuplicate)
	}
	if _, err := f.service.Create(ctx, f.max, f.acme.ID, issues.Input{Title: "Again", Status: issues.StatusDuplicate}); !errors.Is(err, issues.ErrSetDuplicate) {
		t.Errorf("Create() as a Duplicate = %v, want %v", err, issues.ErrSetDuplicate)
	}
	if err := f.service.Unrelate(ctx, f.max, f.acme.ID, 1, issues.RelationDuplicates, 2); err != nil {
		t.Fatal(err)
	}
	if got := f.status(t, 1); got != "backlog" {
		t.Errorf("status once the relation went = %s, want backlog", got)
	}
}

func TestLeaveDuplicate(t *testing.T) {
	update := func(ctx context.Context, f *fixture, p issues.Patch) error {
		if _, err := f.service.Update(ctx, f.max, f.acme.ID, 1, p); err != nil {
			return fmt.Errorf("changing issue 1: %w", err)
		}
		return nil
	}
	for _, tc := range []struct {
		name string
		// leave moves issue 1, a duplicate of 2, out of Duplicate, or deletes an issue.
		leave func(ctx context.Context, f *fixture) error
		// status is issue 1's status after it, and "" for none when it was deleted.
		status   string
		relation []string
	}{
		{"a person sets another status", func(ctx context.Context, f *fixture) error {
			return update(ctx, f, issues.Patch{Status: new(issues.StatusTodo)})
		}, "todo", nil},
		{"a person changes another field", func(ctx context.Context, f *fixture) error {
			return update(ctx, f, issues.Patch{Title: new("Still the same")})
		}, "duplicate closed", []string{"duplicates ACME-2"}},
		{"the original is deleted", func(ctx context.Context, f *fixture) error { return f.service.Delete(ctx, f.olivia, f.acme.ID, 2, 0) }, "backlog", nil},
		{"the duplicate is deleted", func(ctx context.Context, f *fixture) error { return f.service.Delete(ctx, f.olivia, f.acme.ID, 1, 0) }, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, _ := writerFixture(t)
			if _, err := f.service.Relate(ctx, f.max, f.acme.ID, 1, issues.RelationDuplicates, 2); err != nil {
				t.Fatal(err)
			}
			if err := tc.leave(ctx, f); err != nil {
				t.Fatal(err)
			}
			if tc.status == "" {
				originalUnrelated(t, f)
				return
			}
			if got := f.status(t, 1); got != tc.status {
				t.Errorf("status = %s, want %s", got, tc.status)
			}
			if got := f.relations(t, f.max, 1); !slices.Equal(got, tc.relation) {
				t.Errorf("relations = %v, want %v", got, tc.relation)
			}
		})
	}
}

// originalUnrelated checks that issue 2, the original of a duplicate deleted since, has no relation left, and that its
// activity shows the relation added and removed.
func originalUnrelated(t *testing.T, f *fixture) {
	t.Helper()
	if got := f.relations(t, f.max, 2); len(got) != 0 {
		t.Errorf("the original's relations = %v, want none", got)
	}
	if got := kinds(activity(t, f, 2)); !slices.Equal(got, []string{"issue.created", "issue.relation_added", "issue.relation_removed"}) {
		t.Errorf("the original's activity = %v, want the relation added and removed", got)
	}
}

func TestBlockedBy(t *testing.T) {
	ctx := context.Background()
	f, rae := publicFixture(t)
	// Secret's issue 2 blocks website's 1.
	if _, err := f.service.Relate(ctx, f.olivia, f.acme.ID, 2, issues.RelationBlocks, 1); err != nil {
		t.Fatal(err)
	}
	blockedBy := func(v issues.Viewer) (got, listed []string) {
		t.Helper()
		issue, err := f.service.Get(ctx, v, f.acme.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		page, err := f.service.List(ctx, v, f.acme.ID, issues.ListRequest{})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(page.Issues, func(i issues.Issue) bool { return i.Number == 1 })
		if i < 0 {
			t.Fatalf("issues = %+v, want issue 1 among them", page.Issues)
		}
		return issue.BlockedBy, page.Issues[i].BlockedBy
	}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		want   []string
	}{
		{"a triager of every issue", f.tom, []string{"ACME-2"}},
		{"a triager of website alone", rae, nil},
		{"someone from elsewhere", f.nia, nil},
	} {
		if got, listed := blockedBy(tc.viewer); !slices.Equal(got, tc.want) || !slices.Equal(listed, tc.want) {
			t.Errorf("%s: BlockedBy = %q, listed %q; want %q", tc.name, got, listed, tc.want)
		}
	}
	if got := f.relations(t, rae, 1); len(got) != 0 {
		t.Errorf("relations a triager of website reads = %v, want none", got)
	}
	events, err := f.service.Activity(ctx, rae, f.acme.ID, 1)
	if err != nil || slices.Contains(kinds(events), "issue.relation_added") {
		t.Errorf("activity a triager of website reads = %v, %v; want no relation", kinds(events), err)
	}
	events, err = f.service.Activity(ctx, f.tom, f.acme.ID, 1)
	if i := slices.IndexFunc(events, func(e issues.Event) bool { return e.Relation != nil }); err != nil || i < 0 ||
		events[i].Relation.Kind != issues.RelationBlockedBy || events[i].Relation.Issue.Identifier() != "ACME-2" {
		t.Errorf("activity a triager of every issue reads = %+v, %v; want blocked_by ACME-2", events, err)
	}
	if _, err := f.service.Update(ctx, f.olivia, f.acme.ID, 2, issues.Patch{Status: new(issues.StatusCanceled)}); err != nil {
		t.Fatal(err)
	}
	if got, listed := blockedBy(f.tom); len(got) != 0 || len(listed) != 0 {
		t.Errorf("BlockedBy once the blocker closed = %q, listed %q; want none", got, listed)
	}
}
