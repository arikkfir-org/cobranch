package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// withView is a viewer's fixture where Max saved a view, Todo, shared or his own, of the issues in Todo, grouped by
// assignee.
func withView(shared bool, viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withViewBy(maxim, shared, viewer)
}

// withViewBy is withView, with the view saved by whoever owner is.
func withViewBy(owner func(f *orgFixture) *auth.Authentication, shared bool, viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.store.Grant(f.max.User.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
		in := issues.ViewInput{Name: "Todo", Shared: shared, Definition: issues.Definition{GroupBy: []issues.Property{issues.PropertyAssignee},
			Filter: issues.Filter{Conditions: []issues.Condition{{Property: issues.PropertyStatus, Operator: issues.OperatorIs, Values: []string{"todo"}}}}}}
		view, err := f.issues.CreateView(context.Background(), owner(f).User, f.acme.ID, in)
		if err != nil {
			panic(err)
		}
		f.viewKey = view.Key()
		return viewer(f)
	}
}

// pinnedBy is a viewer's fixture where whoever the viewer is pinned the fixture's saved view.
func pinnedBy(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		a := viewer(f)
		if _, err := f.issues.Pin(context.Background(), a.User, f.acme.ID, f.viewKey); err != nil {
			panic(err)
		}
		return a
	}
}

// viewPath is the path of the fixture's saved view, then rest.
func viewPath(rest string) func(f *orgFixture) string {
	return func(f *orgFixture) string { return "/v1/orgs/acme/issue-views/" + f.viewKey + rest }
}

// viewNames checks that a list names the views want names, in its order.
func viewNames(want ...string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		got := []string{}
		for _, v := range decode[struct{ Views []IssueView }](t, body).Views {
			got = append(got, v.Name)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("views = %v, want %v: %s", got, want, body)
		}
	}
}

func TestIssueViewsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "the built-in views, then the shared ones", viewer: withView(true, olivia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issue-views"),
			wantStatus: 200, check: func(t *testing.T, f *orgFixture, body []byte) {
				viewNames("All issues", "Board", "My issues", "Epics", "Todo")(t, f, body)
				views := decode[struct{ Views []IssueView }](t, body).Views
				if !views[0].BuiltIn || views[0].Id != "all" || views[4].BuiltIn || views[4].Owner == nil || views[4].Owner.Id != f.max.User.ID {
					t.Errorf("views = %s", body)
				}
			}},
		{name: "not someone else's own", viewer: withView(false, olivia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issue-views"),
			wantStatus: 200, check: viewNames("All issues", "Board", "My issues", "Epics")},
		{name: "an outsider learns nothing", viewer: nia, method: http.MethodGet, path: fixed("/v1/orgs/acme/issue-views"),
			wantStatus: 404, wantCode: "organization.not_found"},
		{name: "a member saves one of their own", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"),
			body: `{"name":"Mine, by priority","definition":{"layout":"board","sort":["-priority"],` +
				`"filter":{"conditions":[{"property":"assignee","operator":"is","values":["me"]}]}}}`,
			wantStatus: 201, wantHeader: http.Header{"Etag": {`"1"`}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				v := decode[IssueView](t, body)
				d := v.Definition
				if v.Shared || v.Pinned || v.Version != 1 || *d.Layout != "board" || len(*d.GroupBy) != 1 || (*d.GroupBy)[0] != "status" ||
					strings.Join(*d.Sort, ",") != "-priority" || strings.Join(*(*d.Filter.Conditions)[0].Values, ",") != "me" {
					t.Errorf("view = %s", body)
				}
				if got := f.call(&f.max, http.MethodGet, "/v1/orgs/acme/issue-views/"+v.Id, ""); got.Code != 200 {
					t.Errorf("GET its Location = %d", got.Code)
				}
			}},
		{name: "a name too long", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"),
			body: `{"name":"` + strings.Repeat("a", 101) + `"}`, wantStatus: 400},
		{name: "a board of creators", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"),
			body: `{"name":"x","definition":{"layout":"board","groupBy":["creator"]}}`, wantStatus: 400, wantCode: "group_by.invalid"},
		{name: "blank text", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"),
			body:       `{"name":"x","definition":{"filter":{"conditions":[{"property":"text","operator":"contains","values":[" "]}]}}}`,
			wantStatus: 400, wantCode: "filter.invalid"},
		{name: "one more than a principal saves", viewer: func(f *orgFixture) *auth.Authentication {
			for range issues.MaxViews {
				withView(false, maxim)(f)
			}
			return maxim(f)
		}, method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"), body: `{"name":"x"}`, wantStatus: 409, wantCode: "issue_view.too_many"},
		{name: "one the caller holds", viewer: withView(true, olivia), method: http.MethodGet, path: viewPath(""),
			header: http.Header{"If-None-Match": {`"1"`}}, wantStatus: 304},
		{name: "a built-in one", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issue-views/board"), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"0-board"`}}},
		{name: "one that isn't", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issue-views/sideways"),
			wantStatus: 404, wantCode: "issue_view.not_found"},
	})
}

// TestIssueViewGroupLayoutAPI checks that a view keeps how its table draws its groups, that one that names none
// draws separate grids without its empty groups, and that a layout that isn't one is refused.
func TestIssueViewGroupLayoutAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a table drawn as a tree that shows its empty groups", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"),
			body:       `{"name":"Tree","definition":{"groupBy":["status","assignee"],"groupLayout":"tree","emptyGroupsShown":true}}`,
			wantStatus: 201, check: func(t *testing.T, _ *orgFixture, body []byte) {
				d := decode[IssueView](t, body).Definition
				if *d.GroupLayout != "tree" || !*d.EmptyGroupsShown {
					t.Errorf("view = %s", body)
				}
			}},
		{name: "a view that names no group layout draws separate grids", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"),
			body: `{"name":"Grids","definition":{"groupBy":["status"]}}`, wantStatus: 201, check: func(t *testing.T, _ *orgFixture, body []byte) {
				d := decode[IssueView](t, body).Definition
				if *d.GroupLayout != "grids" || *d.EmptyGroupsShown {
					t.Errorf("view = %s", body)
				}
			}},
		{name: "a group layout that isn't", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"),
			body: `{"name":"x","definition":{"groupLayout":"columns"}}`, wantStatus: 400, wantCode: "group_layout.invalid"},
	})
}

// TestIssuesOfAViewAPI checks that a saved view gives a list and its counts their filter and grouping, which the
// request's own replace, and that a list about a repository keeps the view to it.
func TestIssuesOfAViewAPI(t *testing.T) {
	t.Parallel()
	of := func(path, rest string) func(f *orgFixture) string {
		return func(f *orgFixture) string {
			return path + "?view=" + f.viewKey + strings.ReplaceAll(rest, "$website", f.website.ID.String())
		}
	}
	list, groups := "/v1/orgs/acme/issues", "/v1/orgs/acme/issues/groups"
	counted := func(groupBy string, want int) func(t *testing.T, f *orgFixture, body []byte) {
		return func(t *testing.T, _ *orgFixture, body []byte) {
			t.Helper()
			if got := decode[IssueGroups](t, body); got.Count != want || len(got.Groups) != want || len(got.GroupBy) != 1 || string(got.GroupBy[0]) != groupBy {
				t.Errorf("groups = %s, want %d issues, each in a group of its own by %s", body, want, groupBy)
			}
		}
	}
	viewer := withIssues(withView(false, maxim))
	runOrgCases(t, []orgCase{
		{name: "listed, naming their groups", viewer: viewer, method: http.MethodGet, path: of(list, ""), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				issuesListed("ACME-3")(t, f, body)
				if got := decode[struct{ Issues []Issue }](t, body).Issues; got[0].Group == nil || strings.Join(*got[0].Group, ",") != "none" {
					t.Errorf("issues = %s, want ACME-3 in nobody's group", body)
				}
			}},
		{name: "counted", viewer: viewer, method: http.MethodGet, path: of(groups, ""), wantStatus: 200, check: counted("assignee", 1)},
		{name: "listed by the request's own filter", viewer: viewer, method: http.MethodGet,
			path: of(list, "&"+filtered(`{"conditions":[{"property":"status","operator":"is","values":["delivered"]}]}`)), wantStatus: 200, check: issuesListed("ACME-2")},
		{name: "counted by the request's own filter and grouping", viewer: viewer, method: http.MethodGet, path: of(groups, "&groupBy=status&filter=%7B%7D"),
			wantStatus: 200, check: counted("status", 3)},
		{name: "none about a repository", viewer: viewer, method: http.MethodGet, path: of(list, "&repository=$website"), wantStatus: 200, check: issuesListed()},
		{name: "nor counted", viewer: viewer, method: http.MethodGet, path: of(groups, "&repository=$website"), wantStatus: 200, check: counted("assignee", 0)},
		{name: "a page, and a link to the next that keeps the view", viewer: viewer, method: http.MethodGet, path: of(list, "&filter=%7B%7D&limit=1"),
			wantStatus: 200, checkAnswer: func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
				issuesListed("ACME-1")(t, f, rec.Body.Bytes())
				next := list + strings.TrimSuffix(strings.TrimPrefix(rec.Header().Get("Link"), "<"), `>; rel="next"`)
				// Without the view's grouping by assignee, ACME-2 would come second.
				issuesListed("ACME-3")(t, f, f.call(&f.max, http.MethodGet, next, "").Body.Bytes())
			}},
		{name: "not counted by someone else's own view", viewer: withView(false, olivia), method: http.MethodGet, path: of(groups, ""),
			wantStatus: 404, wantCode: "issue_view.not_found"},
	})
}

func TestChangeIssueViewAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "its owner renames it and changes its sort, keeping its filter", viewer: withView(false, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"Todo, urgent first","definition":{"sort":["-priority"]}}`, header: mergePatchAt(`"1"`), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"2"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				v := decode[IssueView](t, body)
				d := v.Definition
				if v.Name != "Todo, urgent first" || strings.Join(*d.Sort, ",") != "-priority" || len(*d.Filter.Conditions) != 1 || len(*d.GroupBy) != 1 {
					t.Errorf("view = %s", body)
				}
			}},
		{name: "its owner draws it as a tree, keeping the rest", viewer: withView(false, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"definition":{"groupLayout":"tree","emptyGroupsShown":true}}`, header: mergePatchAt(`"1"`), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				d := decode[IssueView](t, body).Definition
				if *d.GroupLayout != "tree" || !*d.EmptyGroupsShown || len(*d.Filter.Conditions) != 1 || len(*d.GroupBy) != 1 {
					t.Errorf("view = %s", body)
				}
			}},
		{name: "an owner changes someone else's shared one", viewer: withView(true, olivia), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"x"}`, header: mergePatchAt(`"1"`), wantStatus: 200},
		{name: "a member may not", viewer: withViewBy(olivia, true, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"x"}`, header: mergePatchAt(`"1"`), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a change from an old version", viewer: withView(false, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"x"}`, header: mergePatchAt(`"2"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a change from version 0, which no saved view has", viewer: withView(false, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"x"}`, header: mergePatchAt(`"0"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a change from a built-in view's version", viewer: withView(false, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"x"}`, header: mergePatchAt(`"0-all"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a change from any version", viewer: withView(false, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"x"}`, header: mergePatchAt(`*`), wantStatus: 200},
		{name: "a change made before a pin", viewer: withView(false, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"x"}`, header: mergePatchAt(`"1-pinned"`), wantStatus: 200},
		{name: "a change without If-Match", viewer: withView(false, maxim), method: http.MethodPatch, path: viewPath(""),
			body: `{"name":"x"}`, header: mergePatch, wantStatus: 428, wantCode: "precondition.required"},
		{name: "a built-in one", viewer: olivia, method: http.MethodPatch, path: fixed("/v1/orgs/acme/issue-views/all"),
			body: `{"name":"x"}`, header: mergePatchAt(`"0-all"`), wantStatus: 409, wantCode: "issue_view.built_in"},
		{name: "its owner deletes it", viewer: withView(false, maxim), method: http.MethodDelete, path: viewPath(""),
			header: http.Header{"If-Match": {`"1"`}}, wantStatus: 204, check: func(t *testing.T, f *orgFixture, _ []byte) {
				if got := f.call(&f.max, http.MethodGet, viewPath("")(f), ""); got.Code != 404 {
					t.Errorf("GET after DELETE = %d, want 404", got.Code)
				}
			}},
		{name: "someone else's own is none to them", viewer: withView(false, olivia), method: http.MethodDelete, path: viewPath(""),
			header: http.Header{"If-Match": {`"1"`}}, wantStatus: 404, wantCode: "issue_view.not_found"},
		{name: "a deletion without If-Match", viewer: withView(false, maxim), method: http.MethodDelete, path: viewPath(""), wantStatus: 428},
	})
}

func TestPinIssueViewAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "someone pins a shared view", viewer: withView(true, olivia), method: http.MethodPut, path: viewPath("/pin"), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"1-pinned"`}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				if v := decode[IssueView](t, body); !v.Pinned {
					t.Errorf("view = %s, want it pinned", body)
				}
				if v := decode[IssueView](t, f.call(&f.max, http.MethodGet, viewPath("")(f), "").Body.Bytes()); v.Pinned {
					t.Errorf("Max's view = %+v, want it not pinned for Max", v)
				}
			}},
		{name: "and unpins it", viewer: pinnedBy(withView(true, olivia)), method: http.MethodDelete, path: viewPath("/pin"), wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if v := decode[IssueView](t, f.call(&f.olivia, http.MethodGet, viewPath("")(f), "").Body.Bytes()); v.Pinned {
					t.Errorf("view = %+v, want it not pinned", v)
				}
			}},
		{name: "a pinned view's list says so", viewer: pinnedBy(withView(true, olivia)), method: http.MethodGet, path: fixed("/v1/orgs/acme/issue-views"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if views := decode[struct{ Views []IssueView }](t, body).Views; len(views) != 5 || !views[4].Pinned || views[0].Pinned {
					t.Errorf("views = %s, want Todo alone pinned", body)
				}
			}},
		{name: "a built-in view has no pin", viewer: developer, method: http.MethodPut, path: fixed("/v1/orgs/acme/issue-views/mine/pin"),
			wantStatus: 409, wantCode: "issue_view.built_in"},
		{name: "nor someone else's own", viewer: withView(false, olivia), method: http.MethodPut, path: viewPath("/pin"),
			wantStatus: 404, wantCode: "issue_view.not_found"},
	})
}
