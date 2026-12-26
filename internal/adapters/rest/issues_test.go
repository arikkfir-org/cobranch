package rest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/markdown"
	"cobranch.dev/internal/services/agents/agentstest"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/issues/issuestest"
	"cobranch.dev/internal/services/live/livetest"
	"cobranch.dev/internal/services/repos"
)

// withIssues is a viewer's fixture with Acme's issues, Max and Scout Developers of its website and docs:
// ACME-1, website's, by Max and assigned to him, and docs' ACME-2, delivered, and ACME-3, in Todo, its description
// Markdown.
func withIssues(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		ctx := context.Background()
		docs := repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Slug: "docs", Name: "Docs"}
		f.issueStore.AddRepository(docs)
		f.agentStore.Repos[docs.ID] = agentstest.Repository{Org: f.acme.ID, Slug: "docs"}
		for _, repoID := range []uuid.UUID{f.website.ID, docs.ID} {
			f.store.Grant(f.max.User.ID, auth.RoleDeveloper, auth.ScopeRepository, repoID)
			f.store.Grant(f.scout.ID, auth.RoleDeveloper, auth.ScopeRepository, repoID)
		}
		for _, in := range []struct {
			by *auth.Authentication
			in issues.Input
		}{
			{&f.max, issues.Input{Title: "Show pushes", AssigneeID: f.max.User.ID, RepositoryID: f.website.ID, Priority: issues.PriorityHigh}},
			{&f.olivia, issues.Input{Title: "Done already", RepositoryID: docs.ID, Status: issues.StatusDelivered}},
			{&f.olivia, issues.Input{Title: "Write docs", RepositoryID: docs.ID, Status: issues.StatusTodo, Description: "See [the next](ACME-4)."}},
		} {
			if _, err := f.issues.Create(ctx, in.by.User, f.acme.ID, in.in); err != nil {
				panic(err)
			}
		}
		return viewer(f)
	}
}

var mergePatch = http.Header{"Content-Type": {"application/merge-patch+json"}}

func mergePatchAt(tag string) http.Header {
	return http.Header{"Content-Type": {"application/merge-patch+json"}, "If-Match": {tag}}
}

// onWebsite is body with $repo naming website.
func onWebsite(body string) func(f *orgFixture) string {
	return func(f *orgFixture) string { return strings.ReplaceAll(body, "$repo", f.website.ID.String()) }
}

func TestCreateIssueAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a member creates one", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"),
			bodyOf: onWebsite(`{"repositoryID":"$repo","title":"Show pushes","description":"**Now**","priority":"urgent","status":"todo","estimate":"s"}`), wantStatus: 201,
			wantHeader: http.Header{"Location": {"/v1/orgs/acme/issues/1"}, "Etag": {`"1-ACME-vrq6uzm"`}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				i := decode[Issue](t, body)
				if i.Identifier != "ACME-1" || i.Number != 1 || i.Status != "todo" || i.Estimate != "s" || i.Priority != "urgent" || i.CreatedBy == nil ||
					i.CreatedBy.Id != f.max.User.ID || i.DescriptionFormat != "markdown" || i.DescriptionHTML == nil || !strings.Contains(*i.DescriptionHTML, "<strong>Now</strong>") {
					t.Errorf("issue = %s", body)
				}
			}},
		{name: "one in MDX, which the Console renders", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"),
			bodyOf: onWebsite(`{"repositoryID":"$repo","title":"Show pushes","description":"<Aside>**Now**</Aside>"}`), wantStatus: 201, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if i := decode[Issue](t, body); i.DescriptionFormat != "mdx" || i.DescriptionHTML != nil {
					t.Errorf("issue = %s, want MDX with no HTML", body)
				}
			}},
		{name: "a priority that isn't", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"),
			bodyOf: onWebsite(`{"repositoryID":"$repo","title":"x","priority":"asap"}`), wantStatus: 400},
		{name: "no title", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"), bodyOf: onWebsite(`{"repositoryID":"$repo","title":""}`),
			wantStatus: 400, wantCode: "title.invalid"},
		{name: "no repository", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"), body: `{"title":"x"}`,
			wantStatus: 400, wantCode: "repository.required"},
		{name: "a member who writes no issue there", viewer: maxim, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"),
			bodyOf: onWebsite(`{"repositoryID":"$repo","title":"x"}`), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "an outsider learns nothing", viewer: nia, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"), bodyOf: onWebsite(`{"repositoryID":"$repo","title":"x"}`),
			wantStatus: 404, wantCode: "organization.not_found"},
	})
}

// importBody is an import of issue number, delivered, by Max, with a comment and a reply.
func importBody(number string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		return strings.NewReplacer("$number", number, "$max", f.max.User.ID.String(), "$olivia", f.olivia.User.ID.String(), "$repo", f.website.ID.String()).Replace(
			`{"number":$number,"creatorID":"$max","createdAt":"2026-01-02T03:04:05Z","closedAt":"2026-01-04T03:04:05Z","issue":{"title":"Show pushes","repositoryID":"$repo","status":"delivered"},` +
				`"comments":[{"authorID":"$max","createdAt":"2026-01-03T03:04:05Z","body":"Hello","replies":[{"authorID":"$olivia","createdAt":"2026-01-03T04:04:05Z","body":"Hi"}]}]}`)
	}
}

func TestImportIssueAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "an owner imports one", viewer: olivia, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues/import"), bodyOf: importBody("42"), wantStatus: 201,
			wantHeader: http.Header{"Location": {"/v1/orgs/acme/issues/42"}, "Etag": {`"1-ACME"`}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				i := decode[Issue](t, body)
				closed := time.Date(2026, 1, 4, 3, 4, 5, 0, time.UTC)
				if i.Identifier != "ACME-42" || i.CreatedBy == nil || i.CreatedBy.Id != f.max.User.ID || !i.CreatedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) ||
					i.ClosedAt == nil || !i.ClosedAt.Equal(closed) || !i.UpdatedAt.Equal(closed) {
					t.Errorf("issue = %s", body)
				}
				if c := f.issueStore.Comments[i.Id]; len(c) != 1 || c[0].Body != "Hello" || len(c[0].Replies) != 1 || c[0].Replies[0].AuthorID != f.olivia.User.ID {
					t.Errorf("comments = %+v", c)
				}
			}},
		{name: "a number another issue has", viewer: withIssues(olivia), method: http.MethodPost, path: fixed("/v1/orgs/acme/issues/import"),
			bodyOf: importBody("1"), wantStatus: 409, wantCode: "issue.number_taken"},
		{name: "no number", viewer: olivia, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues/import"), bodyOf: importBody("0"), wantStatus: 400},
		{name: "a member may not", viewer: developer, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues/import"), bodyOf: importBody("42"), wantStatus: 403},
		{name: "an outsider learns nothing", viewer: nia, method: http.MethodPost, path: fixed("/v1/orgs/acme/issues/import"), bodyOf: importBody("42"),
			wantStatus: 404, wantCode: "organization.not_found"},
	})
}

// filtered is the query parameter of a filter, given as JSON.
func filtered(filter string) string {
	return "filter=" + url.QueryEscape(filter)
}

// issuesListed checks that a page lists the issues want names, in its order.
func issuesListed(want ...string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		got := []string{}
		for _, i := range decode[struct{ Issues []Issue }](t, body).Issues {
			got = append(got, i.Identifier)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("issues = %v, want %v: %s", got, want, body)
		}
	}
}

// withEpics is withIssues with ACME-4, an epic about website, which holds ACME-1 and ACME-5, Delivered, and ACME-6, an epic
// that holds ACME-7.
func withEpics(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		ctx := context.Background()
		for _, in := range []issues.Input{{Kind: issues.KindEpic, Title: "Accounts", RepositoryID: f.website.ID},
			{Title: "Log in", RepositoryID: f.website.ID, EpicNumber: 4, Status: issues.StatusDelivered}, {Kind: issues.KindEpic, Title: "Billing", RepositoryID: f.website.ID}, {Title: "Invoices", RepositoryID: f.website.ID, EpicNumber: 6}} {
			if _, err := f.issues.Create(ctx, f.olivia.User, f.acme.ID, in); err != nil {
				panic(err)
			}
		}
		if _, err := f.issues.Update(ctx, f.olivia.User, f.acme.ID, 1, issues.Patch{EpicNumber: new(4), Status: new(issues.StatusInProgress)}); err != nil {
			panic(err)
		}
		return viewer(f)
	})
}

// bodyHolds checks that the answer holds each of want.
func bodyHolds(want ...string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(string(body), w) {
				t.Errorf("body = %s, want it to hold %s", body, w)
			}
		}
	}
}

func TestEpicOrderAPI(t *testing.T) {
	t.Parallel()
	numbers := func(want ...int) func(t *testing.T, f *orgFixture, body []byte) {
		return func(t *testing.T, _ *orgFixture, body []byte) {
			t.Helper()
			var got []int
			for _, i := range decode[struct{ Issues []Issue }](t, body).Issues {
				got = append(got, i.Number)
			}
			if !slices.Equal(got, want) {
				t.Errorf("issues = %v, want %v", got, want)
			}
		}
	}
	order := func(want ...int) func(t *testing.T, f *orgFixture, body []byte) {
		return func(t *testing.T, f *orgFixture, _ []byte) {
			t.Helper()
			page, err := f.issues.List(context.Background(), f.olivia.User, f.acme.ID, issues.ListRequest{EpicNumber: new(4)})
			var got []int
			for _, i := range page.Issues {
				got = append(got, i.Number)
			}
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("the epic's issues = %v, %v; want %v", got, err, want)
			}
		}
	}
	place := func(name, path, body string) orgCase {
		return orgCase{name: name, viewer: withEpics(maxim), method: http.MethodPut, path: fixed("/v1/orgs/acme/issues/" + path), body: body,
			header: http.Header{"Content-Type": {"application/json"}}}
	}
	placed := func(c orgCase, want ...int) orgCase { c.wantStatus, c.check = 204, order(want...); return c }
	refused := func(c orgCase, status int, code string) orgCase { c.wantStatus, c.wantCode = status, code; return c }
	runOrgCases(t, []orgCase{
		{name: "an epic's issues, by number until someone places one", viewer: withEpics(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?epicNumber=4"), wantStatus: 200, check: numbers(1, 5)},
		{name: "sorted, newest first among equals", viewer: withEpics(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?epicNumber=4&sort=estimate"), wantStatus: 200, check: numbers(5, 1)},
		{name: "counted", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/groups?epicNumber=4"), wantStatus: 200,
			check: bodyHolds(`"count":2`)},
		{name: "a page that links the next of the epic's", viewer: withEpics(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?epicNumber=4&limit=1"), wantStatus: 200,
			wantHeader: http.Header{"Link": {`<?cursor=bzE&epicNumber=4&limit=1>; rel="next"`}}, check: numbers(1)},
		{name: "the issues of an issue", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?epicNumber=1"), wantStatus: 200,
			check: numbers()},
		{name: "the issues of number 0, which no epic has", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?epicNumber=0"),
			wantStatus: 200, check: numbers()},
		placed(place("placed before another", "4/order/5", `{"beforeNumber":1}`), 5, 1),
		placed(place("placed after another", "4/order/1", `{"afterNumber":5}`), 5, 1),
		placed(place("placed where it stands", "4/order/1", `{"beforeNumber":5}`), 1, 5),
		refused(place("placed nowhere", "4/order/5", `{}`), 400, "place.invalid"),
		refused(place("placed twice", "4/order/5", `{"beforeNumber":1,"afterNumber":1}`), 400, "place.invalid"),
		refused(place("placed beside an issue of another epic", "4/order/5", `{"beforeNumber":7}`), 400, "place.outside_epic"),
		refused(place("an issue of another epic", "4/order/7", `{"beforeNumber":5}`), 400, "place.outside_epic"),
		refused(place("in an issue that is no epic", "1/order/5", `{"beforeNumber":1}`), 400, "epic.invalid"),
		refused(place("in an epic that isn't", "9/order/5", `{"beforeNumber":1}`), 404, "issue.not_found"),
		refused(place("an issue that isn't", "4/order/9", `{"beforeNumber":1}`), 404, "issue.not_found"),
		{name: "a token without issues.write places nothing", viewer: withEpics(oliviaToken("org.read", "issues.read")), method: http.MethodPut,
			path: fixed("/v1/orgs/acme/issues/4/order/5"), body: `{"beforeNumber":1}`, header: http.Header{"Content-Type": {"application/json"}},
			wantStatus: 403, wantCode: "auth.forbidden"},
	})
}

func TestEpicsAPI(t *testing.T) {
	t.Parallel()
	list := func(property, value string) func(*orgFixture) string {
		return fixed("/v1/orgs/acme/issues?" + filtered(`{"conditions":[{"property":"`+property+`","operator":"is","values":["`+value+`"]}]}`))
	}
	runOrgCases(t, []orgCase{
		{name: "a member creates an epic", viewer: withIssues(maxim), method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"),
			bodyOf: onWebsite(`{"repositoryID":"$repo","title":"Accounts","kind":"epic"}`), wantStatus: 201, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if i := decode[Issue](t, body); i.Kind != "epic" || i.Epic != nil || i.Progress != nil {
					t.Errorf("issue = %s, want an epic without progress", body)
				}
			}},
		{name: "a member creates an issue in one", viewer: withEpics(maxim), method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"),
			bodyOf: onWebsite(`{"repositoryID":"$repo","title":"Sign up","epicNumber":4}`), wantStatus: 201, check: bodyHolds(`"kind":"issue"`, `"identifier":"ACME-4"`)},
		{name: "in an epic that isn't", viewer: withEpics(maxim), method: http.MethodPost, path: fixed("/v1/orgs/acme/issues"),
			bodyOf: onWebsite(`{"repositoryID":"$repo","title":"Sign up","epicNumber":1}`), wantStatus: 400, wantCode: "epic.invalid"},
		{name: "an epic with its progress", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/4"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				i := decode[Issue](t, body)
				if i.Status != "in_progress" || i.StatusOrigin != IssueStatusOriginIssues || i.Progress == nil || *i.Progress != (EpicProgress{IssueCount: 2, DeliveredCount: 1}) {
					t.Errorf("issue = %s, want it in progress by its issues, 1 of 2 delivered", body)
				}
			}},
		{name: "an issue with its epic", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1"), wantStatus: 200,
			check: bodyHolds(`"identifier":"ACME-4","number":4,"status":"in_progress","title":"Accounts"`)},
		{name: "the epic's moves", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/4/activity"), wantStatus: 200,
			check: bodyHolds(`"cause":{"event":"joined","issue":"ACME-5"}`, `"statusOrigin":"issues"`)},
		{name: "the issue's", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1/activity"), wantStatus: 200,
			check: bodyHolds(`{"field":"epic","to":"ACME-4"}`)},
		{name: "a merge patch into another epic", viewer: withEpics(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"epicNumber":6}`, header: mergePatchAt("*"), wantStatus: 200, check: bodyHolds(`"identifier":"ACME-6"`)},
		{name: "a merge patch out of its epic", viewer: withEpics(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"epicNumber":null}`, header: mergePatchAt("*"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if i := decode[Issue](t, body); i.Epic != nil || i.Repository == nil {
					t.Errorf("issue = %s, want it in no epic", body)
				}
			}},
		{name: "a merge patch into no number", viewer: withEpics(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"epicNumber":0}`, header: mergePatchAt("*"), wantStatus: 400, wantCode: "epic.invalid"},
		{name: "an epic into an epic", viewer: withEpics(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/6"),
			body: `{"epicNumber":4}`, header: mergePatchAt("*"), wantStatus: 400, wantCode: "epic.nested"},
		{name: "a list holds no epic", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues"), wantStatus: 200,
			check: issuesListed("ACME-7", "ACME-5", "ACME-3", "ACME-2", "ACME-1")},
		{name: "the epics", viewer: withEpics(maxim), method: http.MethodGet, path: list("kind", "epic"), wantStatus: 200, check: issuesListed("ACME-6", "ACME-4")},
		{name: "the issues of one", viewer: withEpics(maxim), method: http.MethodGet, path: list("epic", "ACME-4"), wantStatus: 200, check: issuesListed("ACME-5", "ACME-1")},
		{name: "the groups by epic", viewer: withEpics(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/groups?groupBy=epic"), wantStatus: 200,
			check: bodyHolds(`"title":"Accounts"},"value":"4"}`, `{"count":2,"value":"none"}`)},
	})
}

// TestIssueTagFollowsItsEpic checks that an issue's ETag changes with what it shows of its epic and with what the viewer
// may do, and an epic's with its progress, none of which changes the issue's own version.
func TestIssueTagFollowsItsEpic(t *testing.T) {
	t.Parallel()
	epic := issues.RelatedIssue{ID: uuid.New(), Title: "Accounts", Status: issues.StatusTodo}
	retitled, moved := epic, epic
	retitled.Title, moved.Status = "Users", issues.StatusInProgress
	seen := map[string]issues.Issue{}
	for _, i := range []issues.Issue{{}, {Epic: &epic}, {Epic: &retitled}, {Epic: &moved}, {Progress: &issues.Progress{IssueCount: 2}},
		{Progress: &issues.Progress{IssueCount: 2, DeliveredCount: 1}}, {Progress: &issues.Progress{IssueCount: 21}},
		{ViewerPermissions: []string{issues.PermRead}}, {ViewerPermissions: []string{issues.PermRead, issues.PermWrite}},
		{ViewerPermissions: []string{issues.PermRead, issues.PermManage}},
		{Repository: &issues.Repository{ID: uuid.New()}, ViewerPermissions: []string{issues.PermRead}},
		{ViewerPermissions: []string{issues.PermRead, issues.PermWrite, issues.PermManage}}} {
		tag := issueTag(i)
		if other, taken := seen[tag]; taken {
			t.Errorf("%+v and %+v have one ETag, %s", i, other, tag)
		}
		seen[tag] = i
	}
}

func TestListIssuesAPI(t *testing.T) {
	t.Parallel()
	open := filtered(`{"conditions":[{"property":"status","operator":"none_of","values":["delivered","canceled"]}]}`)
	runOrgCases(t, []orgCase{
		{name: "every issue, newest first", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				issuesListed("ACME-3", "ACME-2", "ACME-1")(t, f, body)
				list := decode[struct{ Issues []Issue }](t, body).Issues
				if list[2].Repository == nil || list[2].Repository.Slug != "website" || list[0].DescriptionHTML != nil || list[0].Branch != nil || list[0].Group != nil {
					t.Errorf("issues = %s", body)
				}
			}},
		{name: "the open ones", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?" + open), wantStatus: 200,
			check: issuesListed("ACME-3", "ACME-1")},
		{name: "a page, and a link to the next with the filter", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?" + open + "&limit=1"), wantStatus: 200, checkAnswer: func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
				issuesListed("ACME-3")(t, f, rec.Body.Bytes())
				link := rec.Header().Get("Link")
				if !strings.HasPrefix(link, "<?") || !strings.Contains(link, "filter=") || !strings.HasSuffix(link, `>; rel="next"`) {
					t.Fatalf("Link = %q", link)
				}
				next := "/v1/orgs/acme/issues" + strings.TrimSuffix(strings.TrimPrefix(link, "<"), `>; rel="next"`)
				issuesListed("ACME-1")(t, f, f.call(&f.max, http.MethodGet, next, "").Body.Bytes())
			}},
		{name: "the viewer's", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?" + filtered(`{"conditions":[{"property":"assignee","operator":"is","values":["me"]}]}`)), wantStatus: 200,
			check: issuesListed("ACME-1")},
		{name: "nobody's, about docs", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?" + filtered(`{"match":"all","conditions":[{"property":"assignee","operator":"is_not_set"},`+
				`{"property":"text","operator":"contains","values":["docs"]}]}`)), wantStatus: 200, check: issuesListed("ACME-3")},
		{name: "either", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?" + filtered(`{"match":"any","conditions":[{"property":"priority","operator":"is","values":["high"]},`+
				`{"property":"status","operator":"is","values":["delivered"]}]}`)), wantStatus: 200, check: issuesListed("ACME-2", "ACME-1")},
		{name: "by identifiers", viewer: withIssues(maxim), method: http.MethodGet,
			path:       fixed("/v1/orgs/acme/issues?" + filtered(`{"conditions":[{"property":"identifier","operator":"any_of","values":["ACME-1","2"]}]}`)),
			wantStatus: 200, check: issuesListed("ACME-2", "ACME-1")},
		{name: "grouped by status, each issue naming its group", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?groupBy=status"), wantStatus: 200, check: func(t *testing.T, f *orgFixture, body []byte) {
				issuesListed("ACME-1", "ACME-3", "ACME-2")(t, f, body)
				if list := decode[struct{ Issues []Issue }](t, body).Issues; list[0].Group == nil || strings.Join(*list[0].Group, ",") != "backlog" {
					t.Errorf("issues = %s, want ACME-1 in group backlog", body)
				}
			}},
		{name: "one group", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?groupBy=status&group=todo"),
			wantStatus: 200, check: issuesListed("ACME-3")},
		{name: "sorted by priority, from the highest", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?sort=-priority"),
			wantStatus: 200, check: issuesListed("ACME-1", "ACME-3", "ACME-2")},
		{name: "a built-in view", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?view=mine"), wantStatus: 200,
			check: issuesListed("ACME-1")},
		{name: "a view with the request's own grouping", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?view=all&groupBy="),
			wantStatus: 200, check: issuesListed("ACME-3", "ACME-2", "ACME-1")},
	})
}

func TestListIssuesRefusesAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a view that isn't", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?view=" + uuid.NewString()),
			wantStatus: 404, wantCode: "issue_view.not_found"},
		{name: "a filter that isn't JSON", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?filter=status"), wantStatus: 400},
		{name: "an assignee that isn't an ID", viewer: developer, method: http.MethodGet,
			path:       fixed("/v1/orgs/acme/issues?" + filtered(`{"conditions":[{"property":"assignee","operator":"is","values":["max"]}]}`)),
			wantStatus: 400, wantCode: "filter.invalid"},
		{name: "blank text", viewer: developer, method: http.MethodGet,
			path:       fixed("/v1/orgs/acme/issues?" + filtered(`{"conditions":[{"property":"text","operator":"contains","values":[" "]}]}`)),
			wantStatus: 400, wantCode: "filter.invalid"},
		{name: "a grouping by the subject line", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?groupBy=title"),
			wantStatus: 400, wantCode: "group_by.invalid"},
		{name: "a group in capitals", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?groupBy=status&group=TODO"),
			wantStatus: 400, wantCode: "group.invalid"},
		{name: "a sort by four properties", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?sort=status,priority,estimate,created"),
			wantStatus: 400, wantCode: "sort.invalid"},
		{name: "a page of none", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?limit=0"), wantStatus: 400, wantCode: "limit.invalid"},
		{name: "too large a page", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?limit=101"),
			wantStatus: 400, wantCode: "limit.invalid"},
		{name: "a cursor that isn't", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?cursor=x"),
			wantStatus: 400, wantCode: "cursor.invalid"},
	})
}

func TestListIssueGroupsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "by status", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/groups?groupBy=status"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[IssueGroups](t, body)
				if got.Count != 3 || len(got.Groups) != 3 || got.Groups[0].Value != "backlog" || got.Groups[0].Count != 1 || got.Groups[2].Value != "delivered" {
					t.Errorf("groups = %s", body)
				}
			}},
		{name: "by assignee, then status, naming the assignee", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues/groups?groupBy=assignee,status"), wantStatus: 200, check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[IssueGroups](t, body)
				if len(got.Groups) != 2 || got.Groups[0].Principal == nil || got.Groups[0].Principal.Id != f.max.User.ID || got.Groups[1].Value != "none" ||
					got.Groups[1].Count != 2 || got.Groups[1].Groups == nil || len(*got.Groups[1].Groups) != 2 {
					t.Errorf("groups = %s, want Max's, then nobody's in two statuses", body)
				}
			}},
		{name: "a view's grouping", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/groups?view=board"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[IssueGroups](t, body); len(got.GroupBy) != 1 || got.GroupBy[0] != "status" || got.Count != 3 {
					t.Errorf("groups = %s", body)
				}
			}},
		{name: "a filter's issues alone", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues/groups?" + filtered(`{"conditions":[{"property":"status","operator":"is","values":["todo"]}]}`)), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[IssueGroups](t, body); got.Count != 1 || len(got.Groups) != 0 || len(got.GroupBy) != 0 {
					t.Errorf("groups = %s, want one issue and no groups", body)
				}
			}},
		{name: "an outsider learns nothing", viewer: withIssues(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/groups"),
			wantStatus: 404, wantCode: "organization.not_found"},
	})
}

func TestIssuesOfARepositoryAPI(t *testing.T) {
	t.Parallel()
	of := func(path string) func(f *orgFixture) string {
		return func(f *orgFixture) string { return path + f.website.ID.String() }
	}
	groupsCounted := func(want int) func(t *testing.T, f *orgFixture, body []byte) {
		return func(t *testing.T, _ *orgFixture, body []byte) {
			t.Helper()
			if got := decode[IssueGroups](t, body); got.Count != want || len(got.Groups) != want {
				t.Errorf("groups = %s, want %d issues, each in a status of its own", body, want)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "listed", viewer: withIssues(maxim), method: http.MethodGet, path: of("/v1/orgs/acme/issues?repository="), wantStatus: 200,
			check: issuesListed("ACME-1")},
		{name: "counted", viewer: withIssues(maxim), method: http.MethodGet, path: of("/v1/orgs/acme/issues/groups?groupBy=status&repository="),
			wantStatus: 200, check: groupsCounted(1)},
		{name: "none of a repository there isn't", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues?repository=" + uuid.NewString()), wantStatus: 200, check: issuesListed()},
		{name: "nor counted", viewer: withIssues(maxim), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues/groups?groupBy=status&repository=" + uuid.NewString()), wantStatus: 200, check: groupsCounted(0)},
		{name: "a repository's slug, not its ID", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues?repository=website"), wantStatus: 400},
	})
}

func TestPreviewIssueDescriptionAPI(t *testing.T) {
	t.Parallel()
	path := fixed("/v1/orgs/acme/issues/preview")
	asGuest := func(f *orgFixture) *auth.Authentication {
		f.store.AddMember(f.acme.ID, f.nia.User.ID, auth.RoleGuest)
		return &f.nia
	}
	runOrgCases(t, []orgCase{
		{name: "Markdown, rendered as an issue's, kept nowhere", viewer: developer, method: http.MethodPost, path: path,
			body: `{"description":"**Now**, before [the next](ACME-4)"}`, wantStatus: 200, check: func(t *testing.T, f *orgFixture, body []byte) {
				p := decode[IssueDescriptionPreview](t, body)
				if p.DescriptionFormat != "markdown" || p.DescriptionHTML == nil || !strings.Contains(*p.DescriptionHTML, "<strong>Now</strong>") ||
					!strings.Contains(*p.DescriptionHTML, `href="/acme/issues/ACME-4"`) {
					t.Errorf("preview = %s", body)
				}
				if page, err := f.issues.List(t.Context(), f.olivia.User, f.acme.ID, issues.ListRequest{}); err != nil || len(page.Issues) != 0 {
					t.Errorf("List() = %d issues, %v; want none", len(page.Issues), err)
				}
			}},
		{name: "MDX, which the Console renders", viewer: developer, method: http.MethodPost, path: path,
			body: `{"description":"<Aside>**Now**</Aside>"}`, wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if p := decode[IssueDescriptionPreview](t, body); p.DescriptionFormat != "mdx" || p.DescriptionHTML != nil {
					t.Errorf("preview = %s, want MDX with no HTML", body)
				}
			}},
		{name: "empty", viewer: developer, method: http.MethodPost, path: path, body: `{"description":""}`, wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if p := decode[IssueDescriptionPreview](t, body); p.DescriptionFormat != "markdown" || p.DescriptionHTML != nil {
					t.Errorf("preview = %s, want Markdown with no HTML", body)
				}
			}},
		{name: "too long", viewer: developer, method: http.MethodPost, path: path,
			body: `{"description":"` + strings.Repeat("x", issues.MaxDescription+1) + `"}`, wantStatus: 400, wantCode: "description.invalid"},
		{name: "a guest, who saves no description", viewer: asGuest, method: http.MethodPost, path: path, body: `{"description":"x"}`,
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "an outsider learns nothing", viewer: nia, method: http.MethodPost, path: path, body: `{"description":"x"}`,
			wantStatus: 404, wantCode: "organization.not_found"},
	})
}

func TestGetIssueAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "one, rendered, its links beside it", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3"),
			wantStatus: 200, wantHeader: http.Header{"Etag": {`"1-ACME-vrq6uzm"`}, "Cache-Control": {"private, no-cache"}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if i := decode[Issue](t, body); i.DescriptionHTML == nil || !strings.Contains(*i.DescriptionHTML, `href="/acme/issues/ACME-4"`) ||
					i.StatusOrigin != IssueStatusOriginHand {
					t.Errorf("issue = %s", body)
				}
			}},
		{name: "one the caller holds", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3"),
			header: http.Header{"If-None-Match": {`"1-ACME-vrq6uzm"`}}, wantStatus: 304},
		{name: "one renamed since the caller read it", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3"),
			header: http.Header{"If-None-Match": {`"1-ACM"`}}, wantStatus: 200},
		{name: "one that isn't there", viewer: developer, method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/9"),
			wantStatus: 404, wantCode: "issue.not_found"},
	})
}

func TestUpdateIssueAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a merge patch", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"status":"in_progress","estimate":"l","assigneeID":null}`, header: mergePatchAt(`"1-ACME"`), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"2-ACME-vrq6uzm"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				i := decode[Issue](t, body)
				if i.Status != "in_progress" || i.StatusOrigin != IssueStatusOriginHand || i.Estimate != "l" || i.Assignee != nil || i.Repository == nil ||
					i.Title != "Show pushes" || i.Priority != "high" || i.Version != 2 {
					t.Errorf("issue = %s", body)
				}
			}},
		{name: "out of every repository", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"repositoryID":null}`, header: mergePatchAt("*"), wantStatus: 400, wantCode: "repository.required"},
		{name: "who set the status is Cobranch's to say", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"statusOrigin":"branches"}`, header: mergePatchAt("*"), wantStatus: 400, wantCode: "statusOrigin.read_only"},
		{name: "a merge patch that assigns", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/2"),
			body: `{"status":"todo","estimate":"none"}`, header: mergePatchAt("*"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if i := decode[Issue](t, body); i.ClosedAt != nil || i.Estimate != "none" {
					t.Errorf("issue = %s, want it open, with no estimate", body)
				}
			}},
		{name: "an estimate that isn't", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"estimate":"xxl"}`, header: mergePatchAt("*"), wantStatus: 400, wantCode: "estimate.invalid"},
		{name: "a change from an old version", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"title":"x"}`, header: mergePatchAt(`"2-ACME"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a change made before the key changed", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"title":"x"}`, header: mergePatchAt(`"1-AC"`), wantStatus: 200},
		{name: "a change without If-Match", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"),
			body: `{"title":"x"}`, header: mergePatch, wantStatus: 428, wantCode: "precondition.required"},
	})
}

func TestDeleteIssueAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a member may not delete", viewer: withIssues(maxim), method: http.MethodDelete, path: fixed("/v1/orgs/acme/issues/1"),
			header: http.Header{"If-Match": {`"1"`}}, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "an owner deletes", viewer: withIssues(olivia), method: http.MethodDelete, path: fixed("/v1/orgs/acme/issues/1"),
			header: http.Header{"If-Match": {`"1"`}}, wantStatus: 204, check: func(t *testing.T, f *orgFixture, _ []byte) {
				if len(f.issueStore.Issues) != 2 {
					t.Errorf("%d issues left, want 2", len(f.issueStore.Issues))
				}
			}},
		{name: "a deletion without If-Match", viewer: withIssues(olivia), method: http.MethodDelete, path: fixed("/v1/orgs/acme/issues/1"),
			wantStatus: 428},
	})
}

func TestIssueActivityAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "its activity", viewer: withIssues(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1/activity"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				events := decode[struct{ Events []IssueEvent }](t, body).Events
				if len(events) != 1 || events[0].Kind != "issue.created" || events[0].Actor == nil || events[0].Actor.Id != f.max.User.ID {
					t.Errorf("events = %s", body)
				}
			}},
		{name: "a task's start", viewer: withTaskStart(withIssues(maxim)), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1/activity"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				events := decode[struct{ Events []IssueEvent }](t, body).Events
				if len(events) != 2 || events[1].Kind != "issue.task_started" || events[1].Task == nil || events[1].Task.Number != 318 ||
					events[1].Task.Branch == nil || *events[1].Task.Branch != "feature/push-worker" {
					t.Errorf("events = %s", body)
				}
			}},
	})
}

// TestIssueActivityAPIBranchMoves checks how the activity shows the moves an issue's branches made: who set the
// status, and the branch and the event behind the move. A branch of a repository the viewer doesn't read comes
// without its repository's slug and its name.
func TestIssueActivityAPIBranchMoves(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "the moves its branches made", viewer: withBranchMoves(withIssues(maxim)), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1/activity"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				events := decode[struct{ Events []IssueEvent }](t, body).Events
				if len(events) != 3 {
					t.Fatalf("events = %s, want 3", body)
				}
				for i, want := range []struct {
					repository, branch *string
					event              IssueEventCauseEvent
				}{{new("website"), new("acme-1-login"), IssueEventCauseEventReviewed}, {nil, nil, IssueEventCauseEventMerged}} {
					e := events[i+1]
					if e.StatusOrigin == nil || *e.StatusOrigin != IssueStatusOriginBranches || e.Cause == nil || e.Cause.Event != want.event ||
						!equalPtr(e.Cause.Repository, want.repository) || !equalPtr(e.Cause.Branch, want.branch) {
						t.Errorf("event %d = %+v, want %s by the branches, of %v/%v", i+1, e, want.event, want.repository, want.branch)
					}
				}
			}},
	})
}

// withBranchMoves is viewer's fixture with two moves of ACME-1 by its branches: a review of website's acme-1-login,
// and a merge of a branch whose repository the viewer doesn't read.
func withBranchMoves(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		v := viewer(f)
		for _, issue := range f.issueStore.Issues {
			if issue.Number != 1 {
				continue
			}
			f.issueStore.Events[issue.ID] = append(f.issueStore.Events[issue.ID],
				issues.Event{ID: uuid.New(), Kind: "issue.changed", At: time.Now(), StatusOrigin: issues.StatusOriginBranches,
					Changes: []issues.Change{{Field: "status", From: string(issues.StatusInProgress), To: string(issues.StatusInReview)}},
					Cause:   &issues.EventCause{RepositoryID: f.website.ID, RepositorySlug: "website", Branch: "acme-1-login", Event: issues.BranchReviewed}},
				issues.Event{ID: uuid.New(), Kind: "issue.changed", At: time.Now(), StatusOrigin: issues.StatusOriginBranches,
					Changes: []issues.Change{{Field: "status", From: string(issues.StatusInReview), To: string(issues.StatusMerged)}},
					Cause:   &issues.EventCause{RepositoryID: uuid.New(), RepositorySlug: "secret", Branch: "acme-1-api", Event: issues.BranchMerged}})
		}
		return v
	}
}

// equalPtr says whether got and want point to equal values, or are both nil.
func equalPtr[T comparable](got, want *T) bool {
	return (got == nil) == (want == nil) && (got == nil || *got == *want)
}

// withTaskStart is viewer's fixture with an agent's start of task 318 on ACME-1, on website's feature/push-worker.
func withTaskStart(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		v := viewer(f)
		for id := range f.issueStore.Events {
			f.issueStore.Events[id] = append(f.issueStore.Events[id], issues.Event{ID: uuid.New(), Kind: "issue.task_started", At: time.Now(),
				Task: &issues.EventTask{Number: 318, RepoID: f.website.ID, Branch: "feature/push-worker"}})
		}
		return v
	}
}

func TestIssueKeyAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "an organization's issue key", viewer: olivia, method: http.MethodGet, path: fixed("/v1/orgs/acme"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if o := decode[Organization](t, body); o.IssueKey == nil || *o.IssueKey != "ACME" {
					t.Errorf("organization = %s", body)
				}
			}},
		{name: "an owner changes it", viewer: olivia, method: http.MethodPatch, path: fixed("/v1/orgs/acme"), body: `{"issueKey":"AC"}`, header: ifMatchHeader("*"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if o := decode[Organization](t, body); o.IssueKey == nil || *o.IssueKey != "AC" {
					t.Errorf("organization = %s", body)
				}
			}},
		{name: "a key that isn't one", viewer: olivia, method: http.MethodPatch, path: fixed("/v1/orgs/acme"), body: `{"issueKey":"ac"}`, header: ifMatchHeader("*"),
			wantStatus: 400, wantCode: "issue_key.invalid"},
	})
}

// withLinks is withIssues with website's live branches main, feature and fix, and feature linked to ACME-1 by Olivia.
func withLinks(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		for _, name := range []string{"main", "feature", "fix"} {
			f.issueStore.AddBranch(f.website.ID, name)
		}
		if _, err := f.issues.Link(context.Background(), f.olivia.User, f.acme.ID, f.website.ID, "feature", 1, ""); err != nil {
			panic(err)
		}
		return viewer(f)
	})
}

// withPartOf is withLinks with feature also linked to ACME-3 as part of it.
func withPartOf(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withLinks(func(f *orgFixture) *auth.Authentication {
		if _, err := f.issues.Link(context.Background(), f.olivia.User, f.acme.ID, f.website.ID, "feature", 3, issues.VerbPartOf); err != nil {
			panic(err)
		}
		return viewer(f)
	})
}

// wantLinks checks that the answer, a branch's issues, lists those of these identifiers and verbs, in order.
func wantLinks(want ...string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		got := []string{}
		for _, i := range decode[struct{ Issues []BranchIssue }](t, body).Issues {
			got = append(got, i.Identifier+" "+string(i.Verb)+" by "+string(i.LinkOrigin))
		}
		if !slices.Equal(got, want) {
			t.Errorf("issues = %q, want %q: %s", got, want, body)
		}
	}
}

// linksOfBranches is where the website repository's branches are, whose links TestBranchLinksAPI changes and reads.
const linksOfBranches = "/v1/orgs/acme/repos/website/branches/"

func TestBranchLinksAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, append(branchLinkChanges(), branchLinkReads()...))
}

// branchLinkChanges are TestBranchLinksAPI's cases that link, set a verb and unlink.
func branchLinkChanges() []orgCase {
	const branches = linksOfBranches
	const fix = branches + "fix/issues/3"
	return []orgCase{
		{name: "a member links a branch", viewer: withLinks(maxim), method: http.MethodPut, path: fixed(fix), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[BranchIssue](t, body); got != (BranchIssue{Number: 3, Identifier: "ACME-3", Title: "Write docs", Status: "in_progress",
					Priority: "none", Verb: Fixes, LinkOrigin: LinkOriginHand, VerbOrigin: VerbOriginText}) {
					t.Errorf("link = %s", body)
				}
			}},
		{name: "a member links a branch as part of an issue", viewer: withLinks(maxim), method: http.MethodPut, path: fixed(fix), body: `{"verb":"part-of"}`,
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[BranchIssue](t, body); got.Verb != PartOf || got.LinkOrigin != LinkOriginHand || got.VerbOrigin != VerbOriginHand {
					t.Errorf("link = %s, want part of ACME-3, by hand", body)
				}
			}},
		{name: "a member sets a link's verb", viewer: withLinks(maxim), method: http.MethodPut, path: fixed(branches + "feature/issues/1"),
			body: `{"verb":"part-of"}`, wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[BranchIssue](t, body); got.Identifier != "ACME-1" || got.Verb != PartOf || got.VerbOrigin != VerbOriginHand {
					t.Errorf("link = %s, want part of ACME-1, set by hand", body)
				}
			}},
		{name: "a verb that isn't one", viewer: withLinks(maxim), method: http.MethodPut, path: fixed(fix), body: `{"verb":"blocks"}`, wantStatus: 400},
		{name: "main works on no issue", viewer: withLinks(maxim), method: http.MethodPut, path: fixed(branches + "main/issues/3"), wantStatus: 400,
			wantCode: "branch.default"},
		{name: "an issue that isn't", viewer: withLinks(maxim), method: http.MethodPut, path: fixed(branches + "fix/issues/9"), wantStatus: 400,
			wantCode: "issue.invalid"},
		{name: "a branch that doesn't live", viewer: withLinks(maxim), method: http.MethodPut, path: fixed(branches + "gone/issues/3"), wantStatus: 404,
			wantCode: "branch.not_found"},
		{name: "a repository the viewer doesn't read", viewer: maxim, method: http.MethodPut, path: fixed(fix), wantStatus: 404,
			wantCode: "repository.not_found"},
		{name: "a member unlinks a branch", viewer: withPartOf(maxim), method: http.MethodDelete, path: fixed(branches + "feature/issues/1"),
			wantStatus: 204, check: func(t *testing.T, f *orgFixture, _ []byte) {
				links, err := f.issues.OfBranch(context.Background(), f.olivia.User, f.acme.ID, f.website.ID, "feature")
				if err != nil || len(links) != 1 || links[0].Issue.Number != 3 {
					t.Errorf("feature's issues after the unlink = %+v, %v; want ACME-3 alone", links, err)
				}
			}},
		{name: "a member unlinks a branch from an issue it doesn't work on", viewer: withLinks(maxim), method: http.MethodDelete,
			path: fixed(branches + "feature/issues/3"), wantStatus: 204},
	}
}

// branchLinkReads are TestBranchLinksAPI's cases that read a branch's issues, an issue's branches and their events.
func branchLinkReads() []orgCase {
	const branches = linksOfBranches
	return []orgCase{
		{name: "a branch's issues, those it fixes first", viewer: withPartOf(maxim), method: http.MethodGet, path: fixed(branches + "feature/issues"),
			wantStatus: 200, wantTag: `"`, check: wantLinks("ACME-1 fixes by hand", "ACME-3 part-of by hand")},
		{name: "a branch's issues, still those the caller holds", viewer: withPartOf(maxim), method: http.MethodGet,
			path: fixed(branches + "feature/issues?waitSeconds=1"), wantStatus: 304, wantTag: `"`,
			headerFor: held(maxim, fixed(branches+"feature/issues"))},
		{name: "the issues of a branch that doesn't live", viewer: withLinks(maxim), method: http.MethodGet, path: fixed(branches + "gone/issues"),
			wantStatus: 404, wantCode: "branch.not_found"},
		{name: "an issue's branches", viewer: withLinks(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1/branches"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Branches []IssueBranch }](t, body).Branches
				if len(got) != 1 || got[0].Name != "feature" || got[0].Repository.Slug != "website" || got[0].Verb != Fixes ||
					got[0].LinkOrigin != LinkOriginHand || got[0].VerbOrigin != VerbOriginText || got[0].Deleted {
					t.Errorf("branches = %s", body)
				}
			}},
		{name: "an issue shows the live branch linked to it last", viewer: withLinks(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1"),
			wantStatus: 200, wantTag: `"2-ACME-b`, check: func(t *testing.T, f *orgFixture, body []byte) {
				if b := decode[Issue](t, body).Branch; b == nil || b.Name != "feature" || b.Repository.Slug != "website" || b.Repository.Id != f.website.ID {
					t.Errorf("ACME-1 = %s, want website's feature", body)
				}
			}},
		{name: "an issue shows its branches with how far each got", viewer: withLinks(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1"),
			wantStatus: 200, wantTag: `"2-ACME-b`, check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[Issue](t, body).Branches
				if len(got) != 1 || got[0].Name != "feature" || got[0].Repository.Id != f.website.ID || got[0].Deleted || got[0].Stage != BranchStageActive {
					t.Errorf("ACME-1 = %s, want website's feature, active", body)
				}
			}},
		{name: "a branch shows its issues", viewer: withPartOf(olivia), method: http.MethodGet, path: fixed(branches + "feature"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				b := decode[Branch](t, body)
				if b.Issues == nil || len(*b.Issues) != 2 || (*b.Issues)[0].Identifier != "ACME-1" || (*b.Issues)[1].Verb != PartOf {
					t.Errorf("feature = %s, want it fixing ACME-1 and part of ACME-3", body)
				}
			}},
		{name: "a token without issues.read sees no issue", viewer: withLinks(oliviaToken("repo.read")), method: http.MethodGet,
			path: fixed(branches + "feature"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if b := decode[Branch](t, body); b.Issues == nil || len(*b.Issues) != 0 {
					t.Errorf("feature = %s, want no issue", body)
				}
			}},
		{name: "the link in the activity", viewer: withLinks(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1/activity"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				events := decode[struct{ Events []IssueEvent }](t, body).Events
				if len(events) != 3 || events[1].Kind != "issue.branch_linked" || events[1].Branch == nil || events[1].Branch.Name == nil ||
					*events[1].Branch.Name != "feature" || *events[1].Branch.Repository != "website" || events[1].Branch.Origin != LinkOriginHand ||
					events[1].Branch.Verb == nil || *events[1].Branch.Verb != Fixes || events[2].Changes[0].Field != "status" {
					t.Errorf("events = %s", body)
				}
			}},
	}
}

// withRelations is withIssues with ACME-1 blocking ACME-3, by Olivia.
func withRelations(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		if _, err := f.issues.Relate(context.Background(), f.olivia.User, f.acme.ID, 1, issues.RelationBlocks, 3); err != nil {
			panic(err)
		}
		return viewer(f)
	})
}

// withRelated is viewer after ACME-3 is related to ACME-1.
func withRelated(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		if _, err := f.issues.Relate(context.Background(), f.olivia.User, f.acme.ID, 3, issues.RelationRelated, 1); err != nil {
			panic(err)
		}
		return viewer(f)
	})
}

// unrelated checks that ACME-1 and ACME-3 have no relation.
func unrelated(t *testing.T, f *orgFixture, _ []byte) {
	t.Helper()
	for _, number := range []int{1, 3} {
		if got, err := f.issues.Relations(context.Background(), f.olivia.User, f.acme.ID, number); err != nil || len(got) != 0 {
			t.Errorf("ACME-%d's relations after the removal = %+v, %v", number, got, err)
		}
	}
}

// relationsOf reads the relations a list of an issue's relations answers.
func relationsOf(t *testing.T, body []byte) []IssueRelation {
	t.Helper()
	return decode[struct{ Relations []IssueRelation }](t, body).Relations
}

func TestIssueRelationsAPI(t *testing.T) {
	t.Parallel()
	statusOf := func(t *testing.T, f *orgFixture, number int) issues.Status {
		t.Helper()
		issue, err := f.issues.Get(context.Background(), f.olivia.User, f.acme.ID, number)
		if err != nil {
			t.Fatal(err)
		}
		return issue.Status
	}
	runOrgCases(t, []orgCase{
		{name: "a member relates two issues", viewer: withIssues(maxim), method: http.MethodPut, path: fixed("/v1/orgs/acme/issues/1/relations/blocks/3"),
			wantStatus: 200, check: func(t *testing.T, f *orgFixture, body []byte) {
				r := decode[IssueRelation](t, body)
				if r.Kind != "blocks" || r.Issue.Number != 3 || r.Issue.Identifier != "ACME-3" || r.Issue.Status != "todo" || r.CreatedBy == nil ||
					r.CreatedBy.Id != f.max.User.ID {
					t.Errorf("relation = %s", body)
				}
			}},
		{name: "each issue names the relation its own way", viewer: withRelations(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3/relations"),
			wantStatus: 200, wantTag: `"`, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := relationsOf(t, body); len(got) != 1 || got[0].Kind != "blocked_by" || got[0].Issue.Identifier != "ACME-1" {
					t.Errorf("relations = %s", body)
				}
			}},
		{name: "an issue names what blocks it", viewer: withRelations(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3"), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"1-ACME-x1ehorkx-vrq6uzm"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if i := decode[Issue](t, body); !slices.Equal(i.BlockedBy, []string{"ACME-1"}) {
					t.Errorf("ACME-3 = %s, want it blocked by ACME-1", body)
				}
			}},
		{name: "the same relation again", viewer: withRelations(maxim), method: http.MethodPut, path: fixed("/v1/orgs/acme/issues/3/relations/blocked_by/1"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if r := decode[IssueRelation](t, body); r.Kind != "blocked_by" || r.Issue.Number != 1 {
					t.Errorf("relation = %s", body)
				}
			}},
		{name: "a duplicate", viewer: withIssues(maxim), method: http.MethodPut, path: fixed("/v1/orgs/acme/issues/3/relations/duplicates/1"),
			wantStatus: 200, check: func(t *testing.T, f *orgFixture, _ []byte) {
				if got := statusOf(t, f, 3); got != issues.StatusDuplicate {
					t.Errorf("ACME-3 is %s, want duplicate", got)
				}
			}},
	})
}

func TestIssueRelationsActivityAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "the relation in the activity", viewer: withRelations(maxim), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3/activity"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				events := decode[struct{ Events []IssueEvent }](t, body).Events
				if len(events) != 2 || events[1].Kind != "issue.relation_added" || events[1].Relation == nil || events[1].Relation.Kind != "blocked_by" ||
					events[1].Relation.Identifier != "ACME-1" {
					t.Errorf("events = %s", body)
				}
			}},
		{name: "a member removes a relation", viewer: withRelations(maxim), method: http.MethodDelete, path: fixed("/v1/orgs/acme/issues/3/relations/blocked_by/1"),
			wantStatus: 204, check: unrelated},
		{name: "a related relation removed by the issue that added it", viewer: withRelated(maxim), method: http.MethodDelete,
			path: fixed("/v1/orgs/acme/issues/3/relations/related/1"), wantStatus: 204, check: unrelated},
		{name: "a related relation removed by the other issue", viewer: withRelated(maxim), method: http.MethodDelete,
			path: fixed("/v1/orgs/acme/issues/1/relations/related/3"), wantStatus: 204, check: unrelated},
	})
}

func TestIssueRelationsRefusedAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "another relation between the same issues", viewer: withRelations(maxim), method: http.MethodPut,
			path: fixed("/v1/orgs/acme/issues/3/relations/related/1"), wantStatus: 409, wantCode: "relation.exists"},
		{name: "a duplicate set by hand", viewer: withIssues(maxim), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/3"),
			body: `{"status":"duplicate"}`, header: mergePatchAt("*"), wantStatus: 400, wantCode: "status.duplicate"},
		{name: "a kind that isn't", viewer: withIssues(maxim), method: http.MethodPut, path: fixed("/v1/orgs/acme/issues/1/relations/causes/3"),
			wantStatus: 400, wantCode: "relation.invalid"},
		{name: "an issue related to itself", viewer: withIssues(maxim), method: http.MethodPut, path: fixed("/v1/orgs/acme/issues/1/relations/related/1"),
			wantStatus: 400, wantCode: "relation.self"},
		{name: "an issue that isn't", viewer: withIssues(maxim), method: http.MethodPut, path: fixed("/v1/orgs/acme/issues/1/relations/related/9"),
			wantStatus: 404, wantCode: "issue.not_found"},
		{name: "a token without issues.write relates nothing", viewer: withIssues(oliviaToken("org.read", "issues.read")), method: http.MethodPut,
			path: fixed("/v1/orgs/acme/issues/1/relations/blocks/3"), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "an outsider learns nothing", viewer: withRelations(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3/relations"),
			wantStatus: 404, wantCode: "organization.not_found"},
	})
}

// issueLists are what Acme's issue lists and ACME-1's page read, which a read may wait on.
var issueLists = []string{"/v1/orgs/acme/issues", "/v1/orgs/acme/issues?groupBy=status&limit=1", "/v1/orgs/acme/issues/groups?groupBy=status",
	"/v1/orgs/acme/issues/1", "/v1/orgs/acme/issues/1/activity", "/v1/orgs/acme/issues/1/branches", "/v1/orgs/acme/issues/1/relations"}

func TestIssueListsTagged(t *testing.T) {
	t.Parallel()
	for _, list := range issueLists {
		t.Run(list, func(t *testing.T) {
			t.Parallel()
			stale := http.Header{"If-None-Match": {`"stale"`}}
			wait := "&waitSeconds="
			if !strings.Contains(list, "?") {
				wait = "?waitSeconds="
			}
			runOrgCases(t, []orgCase{
				{name: "tagged", viewer: withIssues(olivia), method: "GET", path: fixed(list), wantStatus: 200, wantTag: `"`},
				{name: "still the list the caller holds", viewer: withIssues(olivia), method: "GET", path: fixed(list), wantStatus: 304, wantTag: `"`,
					headerFor: held(olivia, fixed(list))},
				{name: "a wait that sees no change", viewer: withIssues(olivia), method: "GET", path: fixed(list + wait + "1"), wantStatus: 304,
					wantTag: `"`, headerFor: held(olivia, fixed(list))},
				{name: "another list", viewer: withIssues(olivia), method: "GET", path: fixed(list + wait + "15"), header: stale, wantStatus: 200, wantTag: `"`},
				{name: "a wait without a tag answers at once", viewer: withIssues(olivia), method: "GET", path: fixed(list + wait + "15"), wantStatus: 200},
				{name: "a wait past 15 seconds", viewer: withIssues(olivia), method: "GET", path: fixed(list + wait + "16"), header: stale,
					wantStatus: 400, wantCode: "wait.invalid"},
				{name: "a wait as an outsider", viewer: withIssues(nia), method: "GET", path: fixed(list + wait + "1"), header: stale, wantStatus: 404,
					wantCode: "organization.not_found"},
			})
		})
	}
}

func TestIssueWaitGone(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "an issue there isn't", viewer: withIssues(olivia), method: "GET", path: fixed("/v1/orgs/acme/issues/9?waitSeconds=1"),
			header: http.Header{"If-None-Match": {`"1-ACME"`}}, wantStatus: 404, wantCode: "issue.not_found"},
	})
}

// TestBranchWaitsOnItsIssues checks that a branch's read waiting for a change answers once the branch is linked to
// another issue or unlinked, which changes no branch: a branch's page shows the issues its branch works on.
func TestBranchWaitsOnItsIssues(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/branches/feature"
	tests := []struct {
		name   string
		change func(ctx context.Context, t *testing.T, f *orgFixture)
		want   string
	}{
		{name: "the branch unlinked", want: "", change: func(ctx context.Context, t *testing.T, f *orgFixture) {
			if err := f.issues.Unlink(ctx, f.olivia.User, f.acme.ID, f.website.ID, "feature", 1); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "the branch linked to another issue", want: "ACME-1 ACME-3", change: func(ctx context.Context, t *testing.T, f *orgFixture) {
			if _, err := f.issues.Link(ctx, f.olivia.User, f.acme.ID, f.website.ID, "feature", 3, ""); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newOrgFixture(t)
			viewer := withLinks(olivia)(f)
			f.issues = issues.NewService(&lockedIssues{Store: f.issueStore}, markdown.New(nil, nil), auth.NewAuthorizer(f.store)).WithAgents(f.agents, f.agentStore)
			f.issues.SetClock(func() time.Time { return now })
			notifier := &livetest.Notifier{}
			f.code.WithNotifier(notifier)
			f.issues.WithNotifier(notifier)
			rec := waitThrough(t, f, viewer, path, notifier, f.website.ID, func(ctx context.Context) { tt.change(ctx, t, f) })
			var identifiers []string
			if list := decode[Branch](t, rec.Body.Bytes()).Issues; list != nil {
				for _, i := range *list {
					identifiers = append(identifiers, i.Identifier)
				}
			}
			if got := strings.Join(identifiers, " "); rec.Code != http.StatusOK || got != tt.want {
				t.Errorf("after the change = %d, issues %q; want 200, issues %q: %s", rec.Code, got, tt.want, rec.Body)
			}
		})
	}
}

// lockedIssues is the issues' store a test links a branch in while a request follows the branch: the reads the
// branch's follower makes of its links, and the links and unlinks, take its lock.
type lockedIssues struct {
	*issuestest.Store
	mu sync.Mutex
}

func (s *lockedIssues) Branch(ctx context.Context, orgID, repoID uuid.UUID, name string) (issues.Branch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.Store.Branch(ctx, orgID, repoID, name)
	if err != nil {
		return issues.Branch{}, fmt.Errorf("reading the branch: %w", err)
	}
	return b, nil
}

func (s *lockedIssues) ByID(ctx context.Context, issueID uuid.UUID) (issues.Issue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	issue, err := s.Store.ByID(ctx, issueID)
	if err != nil {
		return issues.Issue{}, fmt.Errorf("reading the issue: %w", err)
	}
	return issue, nil
}

func (s *lockedIssues) Link(ctx context.Context, actor uuid.UUID, branch issues.Branch, issueID uuid.UUID, verb issues.Verb) (issues.BranchLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	link, err := s.Store.Link(ctx, actor, branch, issueID, verb)
	if err != nil {
		return issues.BranchLink{}, fmt.Errorf("linking the branch: %w", err)
	}
	return link, nil
}

func (s *lockedIssues) Unlink(ctx context.Context, actor uuid.UUID, branch issues.Branch, issueID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Store.Unlink(ctx, actor, branch, issueID); err != nil {
		return fmt.Errorf("unlinking the branch: %w", err)
	}
	return nil
}

// waitThrough has viewer read path with the ETag of what it reads now and a wait, makes change once both the read's
// followers watch id, wakes id, and answers the read's answer, or fails after a few seconds.
func waitThrough(t *testing.T, f *orgFixture, viewer *auth.Authentication, path string, notifier *livetest.Notifier, id uuid.UUID,
	change func(ctx context.Context)) *httptest.ResponseRecorder {
	t.Helper()
	tag := http.Header{"If-None-Match": {f.callWith(viewer, "GET", path, "", nil).Header().Get("Etag")}}
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- f.callWith(viewer, "GET", path+"?waitSeconds=15", "", tag) }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for notifier.Watching(id) < 2 && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	change(ctx)
	notifier.Wake(id)
	select {
	case rec := <-answered:
		return rec
	case <-time.After(10 * time.Second):
		t.Fatal("no answer after the change")
		return nil
	}
}

// shared gives Nia, once a Guest of Acme, role on ACME-1 alone.
func shared(role string) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		f.store.AddMember(f.acme.ID, f.nia.User.ID, auth.RoleGuest)
		if err := f.issues.Share(context.Background(), f.olivia.User, f.acme.ID, 1, f.nia.User.ID, issues.Role(role)); err != nil {
			panic(err)
		}
		return &f.nia
	})
}

func TestIssueAccessAPI(t *testing.T) {
	t.Parallel()
	const access = "/v1/orgs/acme/issues/1/access"
	grantTo := func(id func(f *orgFixture) uuid.UUID, role string) func(f *orgFixture) string {
		return func(f *orgFixture) string { return `{"principalID":"` + id(f).String() + `","role":"` + role + `"}` }
	}
	maxID := func(f *orgFixture) uuid.UUID { return f.max.User.ID }
	outsiderID := func(*orgFixture) uuid.UUID { return uuid.New() }
	runOrgCases(t, []orgCase{
		{name: "share one", viewer: withIssues(olivia), method: http.MethodPost, path: fixed(access), bodyOf: grantTo(maxID, "editor"), wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				rec := f.call(&f.max, http.MethodGet, access, "")
				if again := f.callWith(&f.max, http.MethodGet, access, "", http.Header{"If-None-Match": {rec.Header().Get("ETag")}}); again.Code != http.StatusNotModified {
					t.Errorf("access again = %d, want 304", again.Code)
				}
				if grants := decode[IssueAccess](t, rec.Body.Bytes()).Grants; len(grants) != 1 || grants[0].PrincipalID != f.max.User.ID ||
					grants[0].Role != "editor" || grants[0].DisplayName != "Max" || grants[0].Kind != "user" {
					t.Errorf("access = %d %s, want Max its editor", rec.Code, rec.Body)
				}
			}},
		{name: "share one with nobody of the organization", viewer: withIssues(olivia), method: http.MethodPost, path: fixed(access),
			bodyOf: grantTo(outsiderID, "reader"), wantStatus: 404, wantCode: "grant.not_found"},
		{name: "share one as its manager", viewer: withIssues(olivia), method: http.MethodPost, path: fixed(access), bodyOf: grantTo(maxID, "manager"), wantStatus: 400},
		{name: "a Developer shares one", viewer: withIssues(maxim), method: http.MethodPost, path: fixed(access), bodyOf: grantTo(maxID, "reader"),
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "its reader reads it", viewer: shared("reader"), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1"), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"1-ACME-r-v6nqesz"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if i := decode[Issue](t, body); i.Repository != nil || !slices.Equal(i.ViewerPermissions, []string{"issues.read"}) {
					t.Errorf("issue = %s, want it without its repository, only to read", body)
				}
			}},
		{name: "its reader lists it alone", viewer: shared("reader"), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues"), wantStatus: 200,
			check: issuesListed("ACME-1")},
		{name: "its reader changes it", viewer: shared("reader"), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"), body: `{"title":"x"}`,
			header: mergePatchAt("*"), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "its reader reads another", viewer: shared("reader"), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3"), wantStatus: 404, wantCode: "issue.not_found"},
		{name: "its editor changes it", viewer: shared("editor"), method: http.MethodPatch, path: fixed("/v1/orgs/acme/issues/1"), body: `{"title":"x"}`,
			header: mergePatchAt("*"), wantStatus: 200, check: bodyHolds(`"viewerPermissions":["issues.read","issues.write"]`)},
		{name: "its editor shares it", viewer: shared("editor"), method: http.MethodPost, path: fixed(access), bodyOf: grantTo(maxID, "reader"),
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "unshare one", viewer: func(f *orgFixture) *auth.Authentication { shared("reader")(f); return &f.olivia }, method: http.MethodDelete,
			path: func(f *orgFixture) string { return access + "/" + f.nia.User.ID.String() }, wantStatus: 204},
		{name: "unshare what nobody holds", viewer: withIssues(olivia), method: http.MethodDelete,
			path: func(f *orgFixture) string { return access + "/" + f.max.User.ID.String() }, wantStatus: 404, wantCode: "grant.not_found"},
	})
}
