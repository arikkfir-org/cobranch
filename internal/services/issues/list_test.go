package issues_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/issues/issuestest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// openIssues asks for every open issue.
func openIssues() issues.ListRequest {
	var values []string
	for _, s := range issues.Statuses {
		if !s.Closed() {
			values = append(values, string(s))
		}
	}
	return withFilter(issues.Condition{Property: issues.PropertyStatus, Operator: issues.OperatorAnyOf, Values: values})
}

// withFilter asks for the issues that meet every one of conditions.
func withFilter(conditions ...issues.Condition) issues.ListRequest {
	return issues.ListRequest{Filter: &issues.Filter{Conditions: conditions}}
}

// listFixture is newFixture with four of Acme's issues: ACME-1 in Backlog, assigned to Tom, urgent and labelled ui;
// ACME-2 in Todo, assigned to Olivia and labelled ui and bug; ACME-3 Merged, about website; and ACME-4 Canceled,
// about secret, which Tom doesn't read. The
// first two belong to no repository.
func listFixture(t *testing.T) (f *fixture, ui, bug issues.Label) {
	t.Helper()
	f = newFixture(t)
	ui, bug = f.label(t, "ui", issues.ColorBlue), f.label(t, "bug", issues.ColorRed)
	f.create(t, f.tom, issues.Input{Title: "One", AssigneeID: f.tom.ID, Priority: issues.PriorityUrgent, LabelIDs: []uuid.UUID{ui.ID}})
	f.create(t, f.tom, issues.Input{Title: "Two", Status: issues.StatusTodo, AssigneeID: f.olivia.ID, LabelIDs: []uuid.UUID{ui.ID, bug.ID}})
	f.create(t, f.tom, issues.Input{Title: "Three", Status: issues.StatusMerged, RepositoryID: f.website.ID})
	f.create(t, f.olivia, issues.Input{Title: "Four", Status: issues.StatusCanceled, RepositoryID: f.secret.ID})
	f.displace(1)
	f.displace(2)
	return f, ui, bug
}

func numbersOf(list []issues.Issue) []int {
	numbers := []int{}
	for _, i := range list {
		numbers = append(numbers, i.Number)
	}
	return numbers
}

// condition is a filter's condition on p, with values.
func condition(p issues.Property, o issues.Operator, values ...string) issues.Condition {
	return issues.Condition{Property: p, Operator: o, Values: values}
}

func TestList(t *testing.T) {
	f, ui, bug := listFixture(t)
	ctx := context.Background()
	secret := f.secret.ID
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		req    issues.ListRequest
		want   []int
		err    error
	}{
		{"no view and no filter lists every issue", f.tom, issues.ListRequest{}, []int{4, 3, 2, 1}, nil},
		{"the open ones", f.tom, openIssues(), []int{3, 2, 1}, nil},
		{"assigned to me", f.tom, withFilter(condition(issues.PropertyAssignee, issues.OperatorIs, issues.ValueMe)), []int{1}, nil},
		{"the same, as someone else", f.olivia, withFilter(condition(issues.PropertyAssignee, issues.OperatorIs, issues.ValueMe)), []int{2}, nil},
		{"the built-in view of my issues", f.tom, issues.ListRequest{View: "mine"}, []int{1}, nil},
		{"a view with a filter and a grouping of the request's own", f.tom, issues.ListRequest{View: "mine", Filter: &issues.Filter{},
			GroupBy: &[]issues.Property{}}, []int{4, 3, 2, 1}, nil},
		{"any of two conditions", f.tom, issues.ListRequest{Filter: &issues.Filter{Match: issues.MatchAny, Conditions: []issues.Condition{
			condition(issues.PropertyStatus, issues.OperatorIs, "canceled"), condition(issues.PropertyAssignee, issues.OperatorIs, issues.ValueMe)}}},
			[]int{4, 1}, nil},
		{"carrying a label", f.tom, withFilter(condition(issues.PropertyLabels, issues.OperatorIs, ui.ID.String())), []int{2, 1}, nil},
		{"carrying none of a label", f.tom, withFilter(condition(issues.PropertyLabels, issues.OperatorNoneOf, bug.ID.String())), []int{4, 3, 1}, nil},
		{"carrying no label", f.tom, withFilter(condition(issues.PropertyLabels, issues.OperatorIsNotSet)), []int{4, 3}, nil},
		{"no priority", f.tom, withFilter(condition(issues.PropertyPriority, issues.OperatorIs, issues.ValueNone)), []int{4, 3, 2}, nil},
		{"a repository I don't read counts as none", f.tom, withFilter(condition(issues.PropertyRepository, issues.OperatorIsNotSet)), []int{4, 2, 1}, nil},
		{"naming it matches nothing", f.tom, withFilter(condition(issues.PropertyRepository, issues.OperatorIs, secret.String())), []int{}, nil},
		{"but its reader finds it", f.olivia, withFilter(condition(issues.PropertyRepository, issues.OperatorIs, secret.String())), []int{4}, nil},
		{"kept to a repository I don't read", f.tom, issues.ListRequest{RepositoryID: &secret}, []int{}, nil},
		{"by identifier", f.tom, withFilter(condition(issues.PropertyText, issues.OperatorContains, "acme-4")), []int{4}, nil},
		{"by text", f.tom, withFilter(condition(issues.PropertyText, issues.OperatorContains, "THR")), []int{3}, nil},
		{"by identifiers, whatever their key", f.tom, withFilter(condition(issues.PropertyIdentifier, issues.OperatorAnyOf, "ACME-1", "3", "OLD-4")),
			[]int{4, 3, 1}, nil},
		{"all but one identifier", f.tom, withFilter(condition(issues.PropertyIdentifier, issues.OperatorIsNot, "acme-2")), []int{4, 3, 1}, nil},
		{"by text between spaces", f.tom, withFilter(condition(issues.PropertyText, issues.OperatorContains, " thr ")), []int{3}, nil},
		{"closed", f.tom, withFilter(condition(issues.PropertyClosed, issues.OperatorIsSet)), []int{4}, nil},
		{"created before now", f.tom, withFilter(condition(issues.PropertyCreated, issues.OperatorBefore, now.Add(1).Format("2006-01-02T15:04:05.999999999Z07:00"))),
			[]int{4, 3, 2, 1}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := f.service.List(ctx, tc.viewer, f.acme.ID, tc.req)
			if failed(t, "List", err, tc.err) {
				return
			}
			if got := numbersOf(page.Issues); !slices.Equal(got, tc.want) {
				t.Errorf("List = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestListByRelations filters by relations, which count only the other issues the viewer reads: ACME-1 blocks ACME-2,
// and ACME-3, about website, relates to ACME-4, about secret. Tess reads only website's issues.
func TestListByRelations(t *testing.T) {
	f, _, _ := listFixture(t)
	ctx := context.Background()
	tess := user("Tess")
	f.orgs.AddUser(tess.ID, tess.DisplayName)
	f.orgs.AddMember(f.acme.ID, tess.ID, auth.RoleGuest)
	triager := orgs.Role{ID: uuid.New(), Name: "Triager", OrgID: f.acme.ID, Permissions: []string{repos.PermRead, issues.PermRead}}
	f.orgs.RepositoryRoles = append(f.orgs.RepositoryRoles, triager)
	f.orgs.Grant(tess.ID, triager.ID, auth.ScopeRepository, f.website.ID)
	idOf := func(number int) uuid.UUID { return f.store.Issues[number-1].ID }
	f.store.Pairs = []issuestest.Pair{{From: idOf(1), To: idOf(2), Kind: issues.RelationBlocks}, {From: idOf(3), To: idOf(4), Kind: issues.RelationRelated}}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		req    issues.ListRequest
		want   []int
	}{
		{"related to anything", f.tom, withFilter(condition(issues.PropertyRelations, issues.OperatorIsSet)), []int{4, 3, 2, 1}},
		{"related to one, whichever way", f.tom, withFilter(condition(issues.PropertyRelations, issues.OperatorIs, idOf(1).String())), []int{2}},
		{"the other way", f.tom, withFilter(condition(issues.PropertyRelations, issues.OperatorIs, idOf(2).String())), []int{1}},
		{"not related to one", f.tom, withFilter(condition(issues.PropertyRelations, issues.OperatorNoneOf, idOf(4).String())), []int{4, 2, 1}},
		{"related to nothing", f.tom, withFilter(condition(issues.PropertyRelations, issues.OperatorIs, issues.ValueNone)), []int{}},
		{"an issue I don't read counts as none", tess, withFilter(condition(issues.PropertyRelations, issues.OperatorIsNotSet)), []int{3}},
		{"naming it matches nothing", tess, withFilter(condition(issues.PropertyRelations, issues.OperatorIs, idOf(4).String())), []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := f.service.List(ctx, tc.viewer, f.acme.ID, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if got := numbersOf(page.Issues); !slices.Equal(got, tc.want) {
				t.Errorf("List = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestListByBranches filters by the branches linked to ACME-1, which has a live one, ACME-2, whose branch is of secret,
// which Max doesn't read, ACME-3, whose branch a person unlinked, and ACME-4, whose branch is archived.
func TestListByBranches(t *testing.T) {
	f, _, _ := listFixture(t)
	ctx := context.Background()
	branches := make([]issues.Branch, 4)
	for n, repoID := range []uuid.UUID{f.website.ID, f.secret.ID, f.website.ID, f.website.ID} {
		branches[n] = f.store.AddBranch(repoID, "work-"+strconv.Itoa(n+1))
		if _, err := f.store.Link(ctx, f.olivia.ID, branches[n], f.store.Issues[n].ID, issues.VerbPartOf); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.store.Unlink(ctx, f.olivia.ID, branches[2], f.store.Issues[2].ID); err != nil {
		t.Fatal(err)
	}
	f.store.Archived[branches[3].ID] = f.store.Live[branches[3].ID]
	delete(f.store.Live, branches[3].ID)
	for _, tc := range []struct {
		name string
		req  issues.ListRequest
		want []int
	}{
		{"with a branch", withFilter(condition(issues.PropertyBranches, issues.OperatorIsSet)), []int{4, 1}},
		{"without one, or with one I don't read", withFilter(condition(issues.PropertyBranches, issues.OperatorIsNotSet)), []int{3, 2}},
		{"with either of two", withFilter(condition(issues.PropertyBranches, issues.OperatorAnyOf, branches[0].ID.String(), branches[3].ID.String())), []int{4, 1}},
		{"naming one I don't read", withFilter(condition(issues.PropertyBranches, issues.OperatorIs, branches[1].ID.String())), []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := f.service.List(ctx, f.tom, f.acme.ID, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if got := numbersOf(page.Issues); !slices.Equal(got, tc.want) {
				t.Errorf("List = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestListRefuses(t *testing.T) {
	f, _, _ := listFixture(t)
	ctx := context.Background()
	refused := func(code string) error { return &orgs.ValidationError{Code: code} }
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		req    issues.ListRequest
		want   error
	}{
		{"a property that isn't", f.tom, withFilter(condition("colour", issues.OperatorIs, "red")), refused("filter.invalid")},
		{"an operator the property doesn't take", f.tom, withFilter(condition(issues.PropertyStatus, issues.OperatorIsSet)), refused("filter.invalid")},
		{"a status that isn't", f.tom, withFilter(condition(issues.PropertyStatus, issues.OperatorIs, "doing")), refused("filter.invalid")},
		{"me for a label", f.tom, withFilter(condition(issues.PropertyLabels, issues.OperatorIs, issues.ValueMe)), refused("filter.invalid")},
		{"two values for is", f.tom, withFilter(condition(issues.PropertyStatus, issues.OperatorIs, "todo", "backlog")), refused("filter.invalid")},
		{"an identifier without a number", f.tom, withFilter(condition(issues.PropertyIdentifier, issues.OperatorIs, "ACME")), refused("filter.invalid")},
		{"a number too large for an issue", f.tom, withFilter(condition(issues.PropertyIdentifier, issues.OperatorIs, "ACME-2147483648")),
			refused("filter.invalid")},
		{"an identifier that is set", f.tom, withFilter(condition(issues.PropertyIdentifier, issues.OperatorIsSet)), refused("filter.invalid")},
		{"blank text", f.tom, withFilter(condition(issues.PropertyText, issues.OperatorContains, " \t")), refused("filter.invalid")},
		{"a time that isn't", f.tom, withFilter(condition(issues.PropertyCreated, issues.OperatorBefore, "yesterday")), refused("filter.invalid")},
		{"too many conditions", f.tom, withFilter(slices.Repeat([]issues.Condition{condition(issues.PropertyClosed, issues.OperatorIsSet)}, 21)...),
			refused("filter.invalid")},
		{"too many values", f.tom, withFilter(condition(issues.PropertyStatus, issues.OperatorAnyOf, slices.Repeat([]string{"todo"}, 101)...)),
			refused("filter.invalid")},
		{"a grouping by one property twice", f.tom, issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyStatus, issues.PropertyStatus}},
			refused("group_by.invalid")},
		{"a sort by text", f.tom, issues.ListRequest{Sort: &[]issues.SortKey{{Property: issues.PropertyText}}}, refused("sort.invalid")},
		{"a group in capitals", f.tom, issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyStatus}, Group: []string{"TODO"}}, refused("group.invalid")},
		{"a group of people that names one", f.tom, issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyStatus, issues.PropertyAssignee},
			Group: []string{"todo", "max"}}, refused("group.invalid")},
		{"a group without a grouping", f.tom, issues.ListRequest{Group: []string{"todo"}}, refused("group.invalid")},
		{"a cursor that isn't", f.tom, issues.ListRequest{Cursor: "nope"}, refused("cursor.invalid")},
		{"too large a page", f.tom, issues.ListRequest{Limit: 101}, refused("limit.invalid")},
		{"a view that isn't", f.tom, issues.ListRequest{View: "theirs"}, issues.ErrViewNotFound},
		{"an outsider", f.nia, issues.ListRequest{}, orgs.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.service.List(ctx, tc.viewer, f.acme.ID, tc.req)
			failed(t, "List", err, tc.want)
		})
	}
}

func TestListPages(t *testing.T) {
	f, _, _ := listFixture(t)
	ctx := context.Background()
	page, err := f.service.List(ctx, f.tom, f.acme.ID, issues.ListRequest{Limit: 3})
	if err != nil || !slices.Equal(numbersOf(page.Issues), []int{4, 3, 2}) || page.Next == "" {
		t.Fatalf("List(limit 3) = %+v, %v; want ACME-4 to ACME-2, then more", page, err)
	}
	rest, err := f.service.List(ctx, f.tom, f.acme.ID, issues.ListRequest{Limit: 3, Cursor: page.Next})
	if err != nil || !slices.Equal(numbersOf(rest.Issues), []int{1}) || rest.Next != "" {
		t.Errorf("List(next) = %+v, %v; want ACME-1 alone", rest, err)
	}
}

func TestGroups(t *testing.T) {
	f, ui, bug := listFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		viewer  issues.Viewer
		req     issues.ListRequest
		total   int
		want    []groupCount
		listed  int
		grouped [][]string
	}{
		{"every issue, once in each of its labels' groups", f.tom, issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyLabels}}, 4,
			[]groupCount{{ui.ID.String(), 2}, {bug.ID.String(), 1}, {issues.ValueNone, 2}}, 5, nil},
		{"the open ones by status", f.tom, func() issues.ListRequest {
			req := openIssues()
			req.GroupBy = &[]issues.Property{issues.PropertyStatus}
			return req
		}(), 3, []groupCount{{"backlog", 1}, {"todo", 1}, {"merged", 1}}, 3, nil},
		{"by a repository I don't read", f.tom, issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyRepository}}, 4,
			[]groupCount{{issues.ValueNone, 3}, {f.website.ID.String(), 1}}, 4, nil},
		{"one group of the view of my issues", f.tom, issues.ListRequest{View: "mine", Group: []string{"backlog"}}, 1, []groupCount{{"backlog", 1}}, 1,
			[][]string{{"backlog"}}},
		{"a whole group of the first level", f.tom,
			issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyLabels, issues.PropertyAssignee}, Group: []string{ui.ID.String()}}, 4,
			[]groupCount{{ui.ID.String(), 2}, {bug.ID.String(), 1}, {issues.ValueNone, 2}}, 2,
			[][]string{{ui.ID.String(), f.olivia.ID.String()}, {ui.ID.String(), f.tom.ID.String()}}},
		{"my group, by me and by my ID in capitals", f.tom,
			issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyAssignee, issues.PropertyCreator},
				Group: []string{issues.ValueMe, strings.ToUpper(f.tom.ID.String())}}, 4,
			[]groupCount{{f.tom.ID.String(), 1}, {f.olivia.ID.String(), 1}, {issues.ValueNone, 2}}, 1,
			[][]string{{f.tom.ID.String(), f.tom.ID.String()}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groups, err := f.service.Groups(ctx, tc.viewer, f.acme.ID, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			got := countsOf(groups.Groups)
			if groups.Count != tc.total || !sameCounts(got, tc.want) {
				t.Errorf("Groups = %d in %+v, want %d in %+v", groups.Count, got, tc.total, tc.want)
			}
			page, err := f.service.List(ctx, tc.viewer, f.acme.ID, tc.req)
			if err != nil || len(page.Issues) != tc.listed {
				t.Fatalf("List = %+v, %v; want %d rows", page, err, tc.listed)
			}
			for n, want := range tc.grouped {
				if !slices.Equal(page.Issues[n].Group, want) {
					t.Errorf("row %d's group = %v, want %v", n, page.Issues[n].Group, want)
				}
			}
		})
	}
}

// TestGroupsOfARenamedLabel checks that a group names its label as it is now, and comes in the order of that name.
func TestGroupsOfARenamedLabel(t *testing.T) {
	f, ui, bug := listFixture(t)
	ctx := context.Background()
	name := "accessibility"
	if _, err := f.service.UpdateLabel(ctx, f.olivia, f.acme.ID, ui.ID, issues.LabelPatch{Name: &name}); err != nil {
		t.Fatal(err)
	}
	groups, err := f.service.Groups(ctx, f.tom, f.acme.ID, issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyLabels}})
	if err != nil {
		t.Fatal(err)
	}
	want := []groupCount{{ui.ID.String(), 2}, {bug.ID.String(), 1}, {issues.ValueNone, 2}}
	if got := countsOf(groups.Groups); !slices.Equal(got, want) || groups.Groups[0].Label.Name != name {
		t.Errorf("Groups = %+v, want %+v, the first named %s", groups.Groups, want, name)
	}
}

// groupCount is a group's value and how many issues it holds.
type groupCount struct {
	value string
	count int
}

// countsOf is the value and count of each of groups.
func countsOf(groups []issues.Group) []groupCount {
	out := []groupCount{}
	for _, g := range groups {
		out = append(out, groupCount{g.Value, g.Count})
	}
	return out
}

// sameCounts reports whether two lists of groups' counts hold the same groups, in any order.
func sameCounts[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

func TestListAsAVisitor(t *testing.T) {
	f, _, _ := listFixture(t)
	ctx := auth.AsVisitor(context.Background())
	f.orgs.AllowPublicAccess(true)
	f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	anonymous := issues.Viewer{Principal: auth.Anonymous}
	page, err := f.service.List(ctx, anonymous, f.acme.ID, issues.ListRequest{View: "all"})
	if err != nil || !slices.Equal(numbersOf(page.Issues), []int{3}) {
		t.Errorf("a visitor's List(all) = %+v, %v; want ACME-3 of the public repository alone", page, err)
	}
	groups, err := f.service.Groups(ctx, anonymous, f.acme.ID, issues.ListRequest{})
	if err != nil || groups.Count != 1 {
		t.Errorf("a visitor's Groups = %+v, %v; want a count of 1", groups, err)
	}
	if _, err := f.service.List(ctx, anonymous, f.acme.ID, issues.ListRequest{View: uuid.NewString()}); !errors.Is(err, issues.ErrViewNotFound) {
		t.Errorf("a visitor's List(a saved view) = %v, want %v", err, issues.ErrViewNotFound)
	}
}
