package graphql

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents/agentstest"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/repos"
)

// withIssues is a viewer of a fixture with Acme's issues, Max and Scout Developers of its website and docs:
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
			{&f.olivia, issues.Input{Title: "Write docs", RepositoryID: docs.ID, Status: issues.StatusTodo, Description: "**Soon**"}},
		} {
			if _, err := f.issues.Create(ctx, in.by.User, f.acme.ID, in.in); err != nil {
				panic(err)
			}
		}
		return viewer(f)
	}
}

func onAcme(document string) func(*orgFixture) string {
	return func(f *orgFixture) string { return strings.ReplaceAll(document, "$org", f.acme.ID.String()) }
}

func TestIssues(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "every issue, newest first", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issueKey issues { issues { identifier status priority assignee { displayName } repository { slug } descriptionHTML branch { name } group } nextCursor } } }`),
			want: []string{`"issueKey":"ACME"`, `{"identifier":"ACME-3","status":"TODO","priority":"NONE","assignee":null,"repository":{"slug":"docs"},"descriptionHTML":null,"branch":null,"group":null}`,
				`{"identifier":"ACME-1","status":"BACKLOG","priority":"HIGH","assignee":{"displayName":"Max"},"repository":{"slug":"website"},"descriptionHTML":null,"branch":null,"group":null}`,
				`"nextCursor":null`}},
		{name: "one, rendered, with its activity", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issue(number: 3) { identifier statusOrigin descriptionFormat descriptionHTML version activity { kind actor { displayName } changes { field } } } } }`),
			want:     []string{`"identifier":"ACME-3","statusOrigin":"HAND","descriptionFormat":"MARKDOWN"`, `\u003cstrong\u003eSoon`, `"activity":[{"kind":"issue.created","actor":{"displayName":"Olivia"},"changes":[]}]`}},
		{name: "a move its branches made", viewer: withBranchMove(withIssues(maxim)),
			document: fixed(`{ organization(slug: "acme") { issue(number: 1) { activity { kind statusOrigin cause { repository branch event } } } } }`),
			want:     []string{`{"kind":"issue.changed","statusOrigin":"BRANCHES","cause":{"repository":"website","branch":"acme-1-login","event":"REVIEWED"}}`}},
		{name: "one that isn't there", viewer: developer, document: fixed(`{ organization(slug: "acme") { issue(number: 9) { identifier } } }`),
			want: []string{`"issue":null`}},
		{name: "a member creates one", viewer: developer,
			document: onWebsite(`mutation { createIssue(organizationID: "$org", input: {repositoryID: "$repo", title: "Show pushes", priority: URGENT, status: TODO, estimate: M}) { identifier status priority estimate createdBy { displayName } version } }`),
			want:     []string{`"identifier":"ACME-1","status":"TODO","priority":"URGENT","estimate":"M","createdBy":{"displayName":"Max"},"version":1`}},
		{name: "one in MDX, which the Console renders", viewer: developer,
			document: onWebsite(`mutation { createIssue(organizationID: "$org", input: {repositoryID: "$repo", title: "Show pushes", description: "<Aside>**Now**</Aside>"}) { descriptionFormat descriptionHTML } }`),
			want:     []string{`"descriptionFormat":"MDX","descriptionHTML":null`}},
		{name: "no title", viewer: developer, document: onWebsite(`mutation { createIssue(organizationID: "$org", input: {repositoryID: "$repo", title: " "}) { identifier } }`),
			wantCode: badUserInput, wantReason: "title.invalid"},
		{name: "an outsider learns nothing", viewer: nia, document: onWebsite(`mutation { createIssue(organizationID: "$org", input: {repositoryID: "$repo", title: "x"}) { identifier } }`),
			wantCode: notFound, wantReason: "organization.not_found"},
		{name: "a patch that clears", viewer: withIssues(maxim),
			document: onAcme(`mutation { updateIssue(organizationID: "$org", number: 1, input: {status: IN_PROGRESS, estimate: XL, assigneeID: null}, expectedVersion: 1) { status assignee { displayName } repository { slug } priority estimate version } }`),
			want:     []string{`"status":"IN_PROGRESS","assignee":null,"repository":{"slug":"website"},"priority":"HIGH","estimate":"XL","version":2`}},
		{name: "a patch that hands it to an agent", viewer: withIssues(maxim), document: func(f *orgFixture) string {
			return onAcme(`mutation { updateIssue(organizationID: "$org", number: 1, input: {assigneeID: "` + f.scout.ID.String() + `"}) { assignee { displayName } task { number state } } }`)(f)
		}, want: []string{`"assignee":{"displayName":"Scout"},"task":{"number":4,"state":"QUEUED"}`}},
		{name: "a patch from an old version", viewer: withIssues(maxim),
			document: onAcme(`mutation { updateIssue(organizationID: "$org", number: 1, input: {title: "x"}, expectedVersion: 2) { version } }`),
			wantCode: conflict, wantReason: "precondition.failed"},
		{name: "a member may not delete", viewer: withIssues(maxim), document: onAcme(`mutation { deleteIssue(organizationID: "$org", number: 1) }`),
			wantCode: forbidden},
		{name: "an owner deletes", viewer: withIssues(olivia), document: onAcme(`mutation { deleteIssue(organizationID: "$org", number: 1, expectedVersion: 1) }`),
			want: []string{`"deleteIssue":true`}},
		{name: "an owner changes the issue key", viewer: olivia,
			document: func(f *orgFixture) string {
				return `mutation { updateOrganization(id: "` + f.acme.ID.String() + `", input: {slug: "acme", name: "Acme", membershipRoleID: "` +
					auth.RoleMember.String() + `", acceptsJoinRequests: true, issueKey: "AC"}) { issueKey } }`
			},
			want: []string{`"issueKey":"AC"`}},
	})
}

func TestImportIssue(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "an owner imports one", viewer: olivia, document: func(f *orgFixture) string {
			return onWebsite(`mutation { importIssue(organizationID: "$org", input: {number: 42, creatorID: "` + f.max.User.ID.String() + `", createdAt: "2026-01-02T03:04:05Z", ` +
				`closedAt: "2026-01-04T03:04:05Z", issue: {repositoryID: "$repo", title: "Show pushes", status: DELIVERED}, comments: [{authorID: "` + f.max.User.ID.String() +
				`", createdAt: "2026-01-03T03:04:05Z", body: "Hello", replies: [{authorID: "` + f.olivia.User.ID.String() + `", createdAt: "2026-01-03T04:04:05Z", body: "Hi"}]}]}) ` +
				`{ identifier createdBy { displayName } createdAt updatedAt closedAt activity { kind actor { displayName } } } }`)(f)
		}, want: []string{`"identifier":"ACME-42","createdBy":{"displayName":"Max"},"createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-04T03:04:05Z","closedAt":"2026-01-04T03:04:05Z",` +
			`"activity":[{"kind":"issue.imported","actor":{"displayName":"Olivia"}}]`}},
		{name: "one under a number another has", viewer: withIssues(olivia), document: func(f *orgFixture) string {
			return onWebsite(`mutation { importIssue(organizationID: "$org", input: {number: 1, creatorID: "` + f.max.User.ID.String() +
				`", createdAt: "2026-01-02T03:04:05Z", issue: {repositoryID: "$repo", title: "x"}}) { identifier } }`)(f)
		}, wantCode: conflict, wantReason: "issue.number_taken"},
		{name: "one by no ID", viewer: olivia, document: onWebsite(`mutation { importIssue(organizationID: "$org", input: {number: 1, creatorID: "max", ` +
			`createdAt: "2026-01-02T03:04:05Z", issue: {repositoryID: "$repo", title: "x"}}) { identifier } }`), wantCode: badUserInput, wantReason: "creatorID.invalid"},
		{name: "a member may not import", viewer: developer, document: func(f *orgFixture) string {
			return onWebsite(`mutation { importIssue(organizationID: "$org", input: {number: 1, creatorID: "` + f.max.User.ID.String() +
				`", createdAt: "2026-01-02T03:04:05Z", issue: {repositoryID: "$repo", title: "x"}}) { identifier } }`)(f)
		}, wantCode: forbidden},
	})
}

// withEpic is withIssues with ACME-4, an epic about website, which holds ACME-1.
func withEpic(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		ctx := context.Background()
		if _, err := f.issues.Create(ctx, f.olivia.User, f.acme.ID, issues.Input{Kind: issues.KindEpic, Title: "Accounts", RepositoryID: f.website.ID, Status: issues.StatusTodo}); err != nil {
			panic(err)
		}
		if _, err := f.issues.Update(ctx, f.olivia.User, f.acme.ID, 1, issues.Patch{EpicNumber: new(4)}); err != nil {
			panic(err)
		}
		return viewer(f)
	})
}

// withFullEpic is withEpic with every issue in ACME-4.
func withFullEpic(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withEpic(func(f *orgFixture) *auth.Authentication {
		for _, number := range []int{2, 3} {
			if _, err := f.issues.Update(context.Background(), f.olivia.User, f.acme.ID, number, issues.Patch{EpicNumber: new(4)}); err != nil {
				panic(err)
			}
		}
		return viewer(f)
	})
}

func TestEpicOrder(t *testing.T) {
	order := func(want ...int) func(t *testing.T, f *orgFixture, body string) {
		return func(t *testing.T, f *orgFixture, body string) {
			t.Helper()
			page, err := f.issues.List(context.Background(), f.olivia.User, f.acme.ID, issues.ListRequest{EpicNumber: new(4)})
			var got []int
			for _, i := range page.Issues {
				got = append(got, i.Number)
			}
			if err != nil || !slices.Equal(got, want) || !strings.Contains(body, `"placeIssueInEpic":true`) {
				t.Errorf("body = %s, the epic's issues = %v, %v; want %v", body, got, err, want)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "an epic's issues, listed and counted", viewer: withFullEpic(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(epicNumber: 4) { issues { number } } issueGroups(epicNumber: 4) { count } none: issueGroups(epicNumber: 1) { count } zero: issueGroups(epicNumber: 0) { count } } }`),
			want:     []string{`"issues":[{"number":1},{"number":2},{"number":3}]`, `"issueGroups":{"count":3}`, `"none":{"count":0}`, `"zero":{"count":0}`}},
		{name: "a member places one before another", viewer: withFullEpic(maxim),
			document: onAcme(`mutation { placeIssueInEpic(organizationID: "$org", epicNumber: 4, number: 3, beforeNumber: 1) }`), check: order(3, 1, 2)},
		{name: "and after another", viewer: withFullEpic(maxim),
			document: onAcme(`mutation { placeIssueInEpic(organizationID: "$org", epicNumber: 4, number: 1, afterNumber: 2) }`), check: order(2, 1, 3)},
		{name: "nowhere", viewer: withFullEpic(maxim),
			document: onAcme(`mutation { placeIssueInEpic(organizationID: "$org", epicNumber: 4, number: 1) }`),
			wantCode: badUserInput, wantReason: "place.invalid"},
		{name: "in no epic", viewer: withFullEpic(maxim),
			document: onAcme(`mutation { placeIssueInEpic(organizationID: "$org", epicNumber: 1, number: 2, afterNumber: 3) }`),
			wantCode: badUserInput, wantReason: "epic.invalid"},
		{name: "in an epic that isn't", viewer: withFullEpic(maxim),
			document: onAcme(`mutation { placeIssueInEpic(organizationID: "$org", epicNumber: 9, number: 2, afterNumber: 3) }`),
			wantCode: notFound, wantReason: "issue.not_found"},
	})
}

func TestEpics(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a member creates one", viewer: developer,
			document: onWebsite(`mutation { createIssue(organizationID: "$org", input: {repositoryID: "$repo", title: "Accounts", kind: EPIC}) { identifier kind epic { number } progress { issueCount } } }`),
			want:     []string{`{"identifier":"ACME-1","kind":"EPIC","epic":null,"progress":null}`}},
		{name: "and an issue in it", viewer: withEpic(maxim),
			document: onWebsite(`mutation { createIssue(organizationID: "$org", input: {repositoryID: "$repo", title: "Sign up", epicNumber: 4}) { kind epic { identifier title status } } }`),
			want:     []string{`{"kind":"ISSUE","epic":{"identifier":"ACME-4","title":"Accounts","status":"BACKLOG"}}`}},
		{name: "in an epic that isn't", viewer: withEpic(maxim),
			document: onWebsite(`mutation { createIssue(organizationID: "$org", input: {repositoryID: "$repo", title: "Sign up", epicNumber: 1}) { kind } }`),
			wantCode: badUserInput, wantReason: "epic.invalid"},
		{name: "one, with its activity", viewer: withEpic(maxim),
			document: fixed(`{ organization(slug: "acme") { issue(number: 4) { status statusOrigin progress { issueCount deliveredCount } activity { cause { branch issue event } } } } }`),
			want: []string{`{"status":"BACKLOG","statusOrigin":"ISSUES","progress":{"issueCount":1,"deliveredCount":0}`,
				`{"cause":{"branch":null,"issue":"ACME-1","event":"JOINED"}}`}},
		{name: "a patch that leaves the epic alone", viewer: withEpic(maxim),
			document: onAcme(`mutation { updateIssue(organizationID: "$org", number: 1, input: {title: "x"}) { epic { number } } }`), want: []string{`"epic":{"number":4}`}},
		{name: "a patch out of its epic", viewer: withEpic(maxim),
			document: onAcme(`mutation { updateIssue(organizationID: "$org", number: 1, input: {epicNumber: null}) { epic { number } } }`), want: []string{`"epic":null`}},
		{name: "a patch into no number", viewer: withEpic(maxim),
			document: onAcme(`mutation { updateIssue(organizationID: "$org", number: 1, input: {epicNumber: 0}) { epic { number } } }`),
			wantCode: badUserInput, wantReason: "epic.invalid"},
		{name: "the epics, and the issues of none", viewer: withEpic(maxim),
			document: fixed(`{ organization(slug: "acme") { epics: issues(filter: {conditions: [{property: KIND, operator: IS, values: ["EPIC"]}]}) { issues { identifier } } others: issues(filter: {conditions: [{property: EPIC, operator: IS, values: ["NONE"]}]}) { issues { identifier } } } }`),
			want:     []string{`"epics":{"issues":[{"identifier":"ACME-4"}]}`, `"others":{"issues":[{"identifier":"ACME-3"},{"identifier":"ACME-2"}]}`}},
		{name: "the groups by epic", viewer: withEpic(maxim),
			document: fixed(`{ organization(slug: "acme") { issueGroups(groupBy: [EPIC]) { groups { value count epic { title } } } } }`),
			want:     []string{`[{"value":"4","count":1,"epic":{"title":"Accounts"}},{"value":"none","count":2,"epic":null}]`}},
	})
}

// withBranchMove is viewer's fixture with a move of ACME-1 by its branches: a review of website's acme-1-login.
func withBranchMove(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		v := viewer(f)
		for _, issue := range f.issueStore.Issues {
			if issue.Number == 1 {
				f.issueStore.Events[issue.ID] = append(f.issueStore.Events[issue.ID], issues.Event{ID: uuid.New(), Kind: "issue.changed", At: time.Now(),
					StatusOrigin: issues.StatusOriginBranches, Changes: []issues.Change{{Field: "status", From: "in_progress", To: "in_review"}},
					Cause: &issues.EventCause{RepositoryID: f.website.ID, RepositorySlug: "website", Branch: "acme-1-login", Event: issues.BranchReviewed}})
			}
		}
		return v
	}
}

func TestIssueDescriptionPreview(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a Markdown draft, rendered as an issue's", viewer: developer,
			document: fixed(`{ organization(slug: "acme") { issueDescriptionPreview(description: "**Now**") { descriptionFormat descriptionHTML } } }`),
			want:     []string{`"descriptionFormat":"MARKDOWN"`, `\u003cstrong\u003eNow`}},
		{name: "an MDX draft, which the Console renders", viewer: developer,
			document: fixed(`{ organization(slug: "acme") { issueDescriptionPreview(description: "<Aside>Now</Aside>") { descriptionFormat descriptionHTML } } }`),
			want:     []string{`"descriptionFormat":"MDX","descriptionHTML":null`}},
		{name: "an outsider previews nothing", viewer: nia,
			document: fixed(`{ organization(slug: "acme") { issueDescriptionPreview(description: "x") { descriptionFormat } } }`),
			want:     []string{`"organization":null`}},
	})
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

func TestIssueRelations(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a member relates two issues", viewer: withIssues(maxim),
			document: onAcme(`mutation { addIssueRelation(organizationID: "$org", number: 1, kind: BLOCKS, other: 3) { kind issue { identifier status } createdBy { displayName } } }`),
			want:     []string{`"addIssueRelation":{"kind":"BLOCKS","issue":{"identifier":"ACME-3","status":"TODO"},"createdBy":{"displayName":"Max"}}`}},
		{name: "each issue names the relation its own way, and the blocked one names what blocks it", viewer: withRelations(maxim),
			document: fixed(`{ organization(slug: "acme") { one: issue(number: 1) { blockedBy relations { kind issue { identifier } } } three: issue(number: 3) { blockedBy relations { kind issue { identifier } } activity { kind relation { kind identifier deleted } } } } }`),
			want: []string{`"one":{"blockedBy":[],"relations":[{"kind":"BLOCKS","issue":{"identifier":"ACME-3"}}]}`,
				`"three":{"blockedBy":["ACME-1"],"relations":[{"kind":"BLOCKED_BY","issue":{"identifier":"ACME-1"}}]`,
				`{"kind":"issue.relation_added","relation":{"kind":"BLOCKED_BY","identifier":"ACME-1","deleted":false}}`}},
		{name: "another relation between the same issues", viewer: withRelations(maxim),
			document: onAcme(`mutation { addIssueRelation(organizationID: "$org", number: 3, kind: RELATED, other: 1) { kind } }`),
			wantCode: conflict, wantReason: "relation.exists"},
		{name: "a duplicate", viewer: withIssues(maxim),
			document: onAcme(`mutation { addIssueRelation(organizationID: "$org", number: 3, kind: DUPLICATES, other: 1) { kind } }`),
			check: func(t *testing.T, f *orgFixture, body string) {
				issue, err := f.issues.Get(context.Background(), f.olivia.User, f.acme.ID, 3)
				if err != nil || issue.Status != issues.StatusDuplicate || !strings.Contains(body, `"kind":"DUPLICATES"`) {
					t.Errorf("body = %s, ACME-3 = %s, %v; want it a duplicate", body, issue.Status, err)
				}
			}},
		{name: "a duplicate set by hand", viewer: withIssues(maxim),
			document: onAcme(`mutation { updateIssue(organizationID: "$org", number: 3, input: {status: DUPLICATE}) { status } }`),
			wantCode: badUserInput, wantReason: "status.duplicate"},
		{name: "an issue related to itself", viewer: withIssues(maxim),
			document: onAcme(`mutation { addIssueRelation(organizationID: "$org", number: 1, kind: RELATED, other: 1) { kind } }`),
			wantCode: badUserInput, wantReason: "relation.self"},
		{name: "a member removes a relation", viewer: withRelations(maxim),
			document: onAcme(`mutation { removeIssueRelation(organizationID: "$org", number: 3, kind: BLOCKED_BY, other: 1) }`),
			check: func(t *testing.T, f *orgFixture, body string) {
				got, err := f.issues.Relations(context.Background(), f.olivia.User, f.acme.ID, 1)
				if err != nil || len(got) != 0 || !strings.Contains(body, `"removeIssueRelation":true`) {
					t.Errorf("body = %s, ACME-1's relations = %+v, %v; want none", body, got, err)
				}
			}},
		{name: "an outsider learns nothing", viewer: withRelations(nia),
			document: onAcme(`mutation { removeIssueRelation(organizationID: "$org", number: 3, kind: BLOCKED_BY, other: 1) }`),
			wantCode: notFound, wantReason: "organization.not_found"},
	})
}

func TestIssueLists(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "the closed ones, by text", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(filter: {conditions: [{property: STATUS, operator: ANY_OF, values: ["DELIVERED", "CANCELED"]}, {property: TEXT, operator: CONTAINS, values: ["o"]}]}) { issues { identifier } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-2"}]`}},
		{name: "a page and its cursor", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(filter: {match: ANY, conditions: [{property: STATUS, operator: IS, values: ["BACKLOG"]}, {property: STATUS, operator: IS, values: ["DELIVERED"]}]}, first: 1) { issues { identifier } nextCursor } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-2"}]`, `"nextCursor":"`}},
		{name: "nobody's, by text", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(filter: {conditions: [{property: ASSIGNEE, operator: IS, values: ["NONE"]}, {property: TEXT, operator: CONTAINS, values: ["docs"]}]}) { issues { identifier } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-3"}]`}},
		{name: "the viewer's", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(view: "mine") { issues { identifier } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-1"}]`}},
		{name: "by identifiers", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(filter: {conditions: [{property: IDENTIFIER, operator: ANY_OF, values: ["acme-1", "3"]}]}) { issues { identifier } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-3"},{"identifier":"ACME-1"}]`}},
		{name: "related to nothing", viewer: withRelations(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(filter: {conditions: [{property: RELATIONS, operator: IS, values: ["NONE"]}]}) { issues { identifier } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-2"}]`}},
		{name: "grouped by status, sorted by priority, each naming its group", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(groupBy: [STATUS], sort: [{property: PRIORITY, descending: true}]) { issues { identifier group } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-1","group":["backlog"]},{"identifier":"ACME-3","group":["todo"]},{"identifier":"ACME-2","group":["delivered"]}]`}},
		{name: "one group", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(groupBy: [STATUS], group: ["todo"]) { issues { identifier } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-3"}]`}},
		{name: "one group, in capitals", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(groupBy: [STATUS, ASSIGNEE], group: ["TODO", "NONE"]) { issues { identifier } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-3"}]`}},
		{name: "counted by assignee, naming them", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issueGroups(groupBy: [ASSIGNEE]) { groupBy count groups { value count principal { displayName } } } } }`),
			want:     []string{`"groupBy":["ASSIGNEE"],"count":3,"groups":[{"value":"`, `","count":1,"principal":{"displayName":"Max"}},{"value":"none","count":2,"principal":null}]`}},
		{name: "a repository's, listed and counted", viewer: withIssues(maxim),
			document: onWebsite(`{ organization(slug: "acme") { issues(repositoryID: "$repo") { issues { identifier } } issueGroups(repositoryID: "$repo") { count } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-1"}]`, `"issueGroups":{"count":1}`}},
		{name: "a repository's slug, not its ID", viewer: developer,
			document: fixed(`{ organization(slug: "acme") { issueGroups(repositoryID: "website") { count } } }`),
			wantCode: notFound, wantReason: "repository.not_found"},
		{name: "an assignee that isn't an ID", viewer: developer,
			document: fixed(`{ organization(slug: "acme") { issues(filter: {conditions: [{property: ASSIGNEE, operator: IS, values: ["max"]}]}) { issues { identifier } } } }`),
			wantCode: badUserInput, wantReason: "filter.invalid"},
		{name: "a view that isn't", viewer: developer, document: fixed(`{ organization(slug: "acme") { issues(view: "sideways") { issues { identifier } } } }`),
			wantCode: notFound, wantReason: "issue_view.not_found"},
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

// onWebsite is document with $org and $repo naming Acme and website.
func onWebsite(document string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		return strings.NewReplacer("$org", f.acme.ID.String(), "$repo", f.website.ID.String()).Replace(document)
	}
}

func TestBranchLinks(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a member links a branch", viewer: withLinks(maxim),
			document: onWebsite(`mutation { linkBranch(organizationID: "$org", repositoryID: "$repo", branch: "fix", number: 3) { issue { identifier status } verb linkOrigin verbOrigin } }`),
			want:     []string{`"linkBranch":{"issue":{"identifier":"ACME-3","status":"IN_PROGRESS"},"verb":"FIXES","linkOrigin":"HAND","verbOrigin":"TEXT"}`}},
		{name: "a member links a branch as part of an issue", viewer: withLinks(maxim),
			document: onWebsite(`mutation { linkBranch(organizationID: "$org", repositoryID: "$repo", branch: "feature", number: 3, verb: PART_OF) { verb verbOrigin } }`),
			want:     []string{`"linkBranch":{"verb":"PART_OF","verbOrigin":"HAND"}`}},
		{name: "main works on no issue", viewer: withLinks(maxim),
			document: onWebsite(`mutation { linkBranch(organizationID: "$org", repositoryID: "$repo", branch: "main", number: 3) { verb } }`),
			wantCode: badUserInput, wantReason: "branch.default"},
		{name: "a branch that doesn't live", viewer: withLinks(maxim),
			document: onWebsite(`mutation { linkBranch(organizationID: "$org", repositoryID: "$repo", branch: "gone", number: 3) { verb } }`),
			wantCode: notFound, wantReason: "branch.not_found"},
		{name: "a member unlinks a branch", viewer: withLinks(maxim),
			document: onWebsite(`mutation { unlinkBranch(organizationID: "$org", repositoryID: "$repo", branch: "feature", number: 1) }`),
			want:     []string{`"unlinkBranch":true`}},
		{name: "an issue's branches and the link in its activity", viewer: withLinks(maxim),
			document: fixed(`{ organization(slug: "acme") { issue(number: 1) { status branches { repository { slug } name deleted verb linkOrigin verbOrigin } activity { kind branch { repository name origin verb previousVerb } } } } }`),
			want: []string{`"status":"IN_PROGRESS"`,
				`"branches":[{"repository":{"slug":"website"},"name":"feature","deleted":false,"verb":"FIXES","linkOrigin":"HAND","verbOrigin":"TEXT"}]`,
				`{"kind":"issue.branch_linked","branch":{"repository":"website","name":"feature","origin":"HAND","verb":"FIXES","previousVerb":null}}`}},
		{name: "a task's start in an issue's activity", viewer: withIssues(func(f *orgFixture) *auth.Authentication {
			for id := range f.issueStore.Events {
				f.issueStore.Events[id] = append(f.issueStore.Events[id], issues.Event{ID: uuid.New(), Kind: "issue.task_started", At: time.Now(),
					Task: &issues.EventTask{Number: 318, RepoID: f.website.ID, Branch: "feature/push-worker"}})
			}
			return &f.max
		}),
			document: fixed(`{ organization(slug: "acme") { issue(number: 1) { activity { kind task { number branch } } } } }`),
			want:     []string{`{"kind":"issue.task_started","task":{"number":318,"branch":"feature/push-worker"}}`}},
		{name: "an issue shows the live branch linked to it last", viewer: withLinks(maxim),
			document: fixed(`{ organization(slug: "acme") { issues { issues { identifier branch { repositoryID repositorySlug name } } } } }`),
			check: func(t *testing.T, f *orgFixture, body string) {
				want := `{"identifier":"ACME-1","branch":{"repositoryID":"` + f.website.ID.String() + `","repositorySlug":"website","name":"feature"}}`
				if !strings.Contains(body, want) {
					t.Errorf("body = %s, want %s", body, want)
				}
			}},
		{name: "a branch shows its issues", viewer: withLinks(olivia),
			document: fixed(`{ organization(slug: "acme") { repository(slug: "website") { feature: branch(name: "feature") { issues { issue { identifier } verb linkOrigin } } main: branch(name: "main") { issues { verb } } } } }`),
			want:     []string{`"feature":{"issues":[{"issue":{"identifier":"ACME-1"},"verb":"FIXES","linkOrigin":"HAND"}]}`, `"main":{"issues":[]}`}},
		{name: "a branch's issues name what blocks one", viewer: withLinks(func(f *orgFixture) *auth.Authentication {
			if _, err := f.issues.Relate(context.Background(), f.olivia.User, f.acme.ID, 3, issues.RelationBlocks, 1); err != nil {
				panic(err)
			}
			return &f.max
		}),
			document: fixed(`{ organization(slug: "acme") { repository(slug: "website") { branch(name: "feature") { issues { issue { identifier blockedBy } } } } } }`),
			want:     []string{`"issues":[{"issue":{"identifier":"ACME-1","blockedBy":["ACME-3"]}}]`}},
	})
}

func TestIssueAccess(t *testing.T) {
	onIssue := func(mutation string) func(f *orgFixture) string {
		return func(f *orgFixture) string {
			return strings.NewReplacer("$org", f.acme.ID.String(), "$max", f.max.User.ID.String()).Replace("mutation { " + mutation + " }")
		}
	}
	shared := func(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
		return withIssues(func(f *orgFixture) *auth.Authentication {
			if err := f.issues.Share(context.Background(), f.olivia.User, f.acme.ID, 1, f.max.User.ID, issues.RoleEditor); err != nil {
				panic(err)
			}
			return viewer(f)
		})
	}
	runOrgCases(t, []orgCase{
		{name: "the Owner shares one", viewer: withIssues(olivia), document: onIssue(`shareIssue(organizationID: "$org", number: 1, principalID: "$max", role: READER)`),
			want: []string{`"shareIssue":true`}},
		{name: "a Developer shares one", viewer: withIssues(maxim), document: onIssue(`shareIssue(organizationID: "$org", number: 1, principalID: "$max", role: READER)`),
			wantCode: forbidden},
		{name: "whom it is shared with", viewer: shared(maxim), document: fixed(`{ organization(slug: "acme") { issue(number: 1) { viewerPermissions access { displayName kind role } } } }`),
			want: []string{`"viewerPermissions":["issues.read","issues.write"],"access":[{"displayName":"Max","kind":"user","role":"EDITOR"}]`}},
		{name: "the Owner takes it back", viewer: shared(olivia), document: onIssue(`unshareIssue(organizationID: "$org", number: 1, principalID: "$max")`),
			want: []string{`"unshareIssue":true`}},
		{name: "what nobody holds", viewer: withIssues(olivia), document: onIssue(`unshareIssue(organizationID: "$org", number: 1, principalID: "$max")`),
			wantCode: notFound, wantReason: "grant.not_found"},
	})
}
