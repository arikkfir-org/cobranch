package graphql

import (
	"context"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// withSavedView is a viewer of a fixture where Max saved a view, Todo, shared or his own, of the issues in Todo,
// grouped by assignee. Its ID stands for $view in a document.
func withSavedView(shared bool, viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.store.Grant(f.max.User.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
		in := issues.ViewInput{Name: "Todo", Shared: shared, Definition: issues.Definition{GroupBy: []issues.Property{issues.PropertyAssignee},
			Filter: issues.Filter{Conditions: []issues.Condition{{Property: issues.PropertyStatus, Operator: issues.OperatorIs, Values: []string{"todo"}}}}}}
		view, err := f.issues.CreateView(context.Background(), f.max.User, f.acme.ID, in)
		if err != nil {
			panic(err)
		}
		f.viewKey = view.Key()
		return viewer(f)
	}
}

// onView is onAcme, with the fixture's saved view for $view.
func onView(document string) func(*orgFixture) string {
	return func(f *orgFixture) string { return strings.ReplaceAll(onAcme(document)(f), "$view", f.viewKey) }
}

// viewAfter checks that the fixture's saved view, as viewer reads it once a case has run, is want: null, or whether the
// viewer pinned it.
func viewAfter(viewer func(f *orgFixture) *auth.Authentication, want string) func(t *testing.T, f *orgFixture, body string) {
	return func(t *testing.T, f *orgFixture, _ string) {
		t.Helper()
		if got := f.query(viewer(f), onView(`{ organization(slug: "acme") { issueView(id: "$view") { pinned } } }`)(f)); !strings.Contains(got, `"issueView":`+want) {
			t.Errorf("the view is then %s, want %s", got, want)
		}
	}
}

func TestIssuesOfAView(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a saved view's, listed and counted", viewer: withIssues(withSavedView(false, maxim)),
			document: onView(`{ organization(slug: "acme") { issues(view: "$view") { issues { identifier group } } issueGroups(view: "$view") { groupBy count } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-3","group":["none"]}]`, `"issueGroups":{"groupBy":["ASSIGNEE"],"count":1}`}},
		{name: "with the request's own filter and grouping", viewer: withIssues(withSavedView(false, maxim)),
			document: onView(`{ organization(slug: "acme") { issueGroups(view: "$view", filter: {}, groupBy: [STATUS]) { groupBy count } } }`),
			want:     []string{`"issueGroups":{"groupBy":["STATUS"],"count":3}`}},
		{name: "someone else's own view", viewer: withSavedView(false, olivia),
			document: onView(`{ organization(slug: "acme") { issueGroups(view: "$view") { count } } }`), wantCode: notFound, wantReason: "issue_view.not_found"},
	})
}

func TestIssueViews(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "the built-in views, then the shared ones", viewer: withSavedView(true, olivia),
			document: fixed(`{ organization(slug: "acme") { issueViews { id name builtIn shared owner { displayName } definition { layout groupBy filter { match conditions { property operator values } } } } } }`),
			want: []string{`{"id":"all","name":"All issues","builtIn":true,"shared":true,"owner":null,"definition":{"layout":"TABLE","groupBy":["STATUS"],"filter":{"match":"ALL","conditions":[]}}}`,
				`{"id":"mine","name":"My issues","builtIn":true,"shared":true,"owner":null,"definition":{"layout":"TABLE","groupBy":["STATUS"],"filter":{"match":"ALL","conditions":[{"property":"ASSIGNEE","operator":"IS","values":["ME"]}]}}}`,
				`{"id":"epics","name":"Epics","builtIn":true,"shared":true,"owner":null,"definition":{"layout":"TABLE","groupBy":[],"filter":{"match":"ALL","conditions":[{"property":"KIND","operator":"IS","values":["EPIC"]}]}}}`,
				`"name":"Todo","builtIn":false,"shared":true,"owner":{"displayName":"Max"},"definition":{"layout":"TABLE","groupBy":["ASSIGNEE"],"filter":{"match":"ALL","conditions":[{"property":"STATUS","operator":"IS","values":["TODO"]}]}}}`}},
		{name: "not someone else's own", viewer: withSavedView(false, olivia), document: onView(`{ organization(slug: "acme") { issueView(id: "$view") { name } } }`),
			want: []string{`"issueView":null`}},
		{name: "a member saves one of their own", viewer: developer,
			document: onAcme(`mutation { createIssueView(organizationID: "$org", input: {name: "Mine", definition: {layout: BOARD, sort: [{property: PRIORITY, descending: true}], filter: {conditions: [{property: ASSIGNEE, operator: IS, values: ["ME"]}]}}}) { name shared pinned version definition { layout groupBy sort { property descending } } } }`),
			want:     []string{`"name":"Mine","shared":false,"pinned":false,"version":1,"definition":{"layout":"BOARD","groupBy":["STATUS"],"sort":[{"property":"PRIORITY","descending":true}]}`}},
		{name: "a member saves a tree that shows its empty groups", viewer: developer,
			document: onAcme(`mutation { createIssueView(organizationID: "$org", input: {name: "Tree", definition: {groupBy: [STATUS, ASSIGNEE], groupLayout: TREE, emptyGroupsShown: true}}) { definition { groupLayout emptyGroupsShown } } }`),
			want:     []string{`"definition":{"groupLayout":"TREE","emptyGroupsShown":true}`}},
		{name: "a view that names no group layout draws separate grids", viewer: developer,
			document: onAcme(`mutation { createIssueView(organizationID: "$org", input: {name: "Grids"}) { definition { groupLayout emptyGroupsShown } } }`),
			want:     []string{`"definition":{"groupLayout":"GRIDS","emptyGroupsShown":false}`}},
		{name: "a board of creators", viewer: developer,
			document: onAcme(`mutation { createIssueView(organizationID: "$org", input: {name: "x", definition: {layout: BOARD, groupBy: [CREATOR]}}) { id } }`),
			wantCode: badUserInput, wantReason: "group_by.invalid"},
		{name: "its owner changes its sort, keeping its filter", viewer: withSavedView(false, maxim),
			document: onView(`mutation { updateIssueView(organizationID: "$org", id: "$view", input: {name: "Todo, urgent first", definition: {sort: [{property: PRIORITY}]}}, expectedVersion: 1) { name version definition { groupBy sort { property } filter { conditions { property } } } } }`),
			want:     []string{`"name":"Todo, urgent first","version":2,"definition":{"groupBy":["ASSIGNEE"],"sort":[{"property":"PRIORITY"}],"filter":{"conditions":[{"property":"STATUS"}]}}`}},
		{name: "a change from an old version", viewer: withSavedView(false, maxim),
			document: onView(`mutation { updateIssueView(organizationID: "$org", id: "$view", input: {name: "x"}, expectedVersion: 2) { version } }`),
			wantCode: conflict, wantReason: "precondition.failed"},
		{name: "a built-in one", viewer: olivia, document: onAcme(`mutation { updateIssueView(organizationID: "$org", id: "all", input: {name: "x"}) { version } }`),
			wantCode: conflict, wantReason: "issue_view.built_in"},
		{name: "someone pins a shared view", viewer: withSavedView(true, olivia), document: onView(`mutation { pinIssueView(organizationID: "$org", id: "$view") { pinned } }`),
			want: []string{`"pinned":true`}},
		{name: "and unpins it", viewer: withSavedView(true, func(f *orgFixture) *auth.Authentication {
			if _, err := f.issues.Pin(context.Background(), f.olivia.User, f.acme.ID, f.viewKey); err != nil {
				panic(err)
			}
			return olivia(f)
		}), document: onView(`mutation { unpinIssueView(organizationID: "$org", id: "$view") }`), want: []string{`"unpinIssueView":true`}, check: viewAfter(olivia, `{"pinned":false}`)},
		{name: "its owner deletes it", viewer: withSavedView(false, maxim), document: onView(`mutation { deleteIssueView(organizationID: "$org", id: "$view", expectedVersion: 1) }`),
			want: []string{`"deleteIssueView":true`}, check: viewAfter(maxim, "null")},
		{name: "someone else's own is none to them", viewer: withSavedView(false, olivia),
			document: onView(`mutation { deleteIssueView(organizationID: "$org", id: "$view") }`), wantCode: notFound, wantReason: "issue_view.not_found"},
	})
}
