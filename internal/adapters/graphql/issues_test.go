package graphql

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// withIssues is a viewer of a fixture with Acme's issues, Max a Developer of website: ACME-1, by Max, assigned to him
// and about website, ACME-2 delivered, and ACME-3 in Todo, its description Markdown.
func withIssues(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		ctx := context.Background()
		f.store.Grant(f.max.User.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
		for _, in := range []struct {
			by *auth.Authentication
			in issues.Input
		}{
			{&f.max, issues.Input{Title: "Show pushes", AssigneeID: f.max.User.ID, RepositoryID: f.website.ID, Priority: issues.PriorityHigh}},
			{&f.olivia, issues.Input{Title: "Done already", Status: issues.StatusDelivered}},
			{&f.olivia, issues.Input{Title: "Write docs", Status: issues.StatusTodo, Description: "**Soon**"}},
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
		{name: "the open ones, newest first", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issueKey issues { issues { identifier status priority assignee { displayName } repository { slug } descriptionHTML branch { name } } nextCursor counts { openCount closedCount } } } }`),
			want: []string{`"issueKey":"ACME"`, `{"identifier":"ACME-3","status":"TODO","priority":"NONE","assignee":null,"repository":null,"descriptionHTML":null,"branch":null}`,
				`{"identifier":"ACME-1","status":"BACKLOG","priority":"HIGH","assignee":{"displayName":"Max"},"repository":{"slug":"website"},"descriptionHTML":null,"branch":null}`,
				`"nextCursor":null`, `"counts":{"openCount":2,"closedCount":1}`}},
		{name: "the closed ones, counted with the open", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(filter: {statuses: [DELIVERED, CANCELED], text: "o"}) { issues { identifier } counts { openCount closedCount } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-2"}]`, `"counts":{"openCount":2,"closedCount":1}`}},
		{name: "a page and its cursor", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(filter: {statuses: [BACKLOG, DELIVERED]}, first: 1) { issues { identifier } nextCursor } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-2"}]`, `"nextCursor":"`}},
		{name: "nobody's, by text", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issues(filter: {assigneeID: "none", text: "docs"}) { issues { identifier } } } }`),
			want:     []string{`"issues":[{"identifier":"ACME-3"}]`}},
		{name: "an assignee that isn't an ID", viewer: maxim,
			document: fixed(`{ organization(slug: "acme") { issues(filter: {assigneeID: "max"}) { issues { identifier } } } }`),
			wantCode: badUserInput, wantReason: "assignee.invalid"},
		{name: "one, rendered, with its activity", viewer: withIssues(maxim),
			document: fixed(`{ organization(slug: "acme") { issue(number: 3) { identifier descriptionHTML version activity { kind actor { displayName } changes { field } } } } }`),
			want:     []string{`"identifier":"ACME-3"`, `\u003cstrong\u003eSoon`, `"activity":[{"kind":"issue.created","actor":{"displayName":"Olivia"},"changes":[]}]`}},
		{name: "one that isn't there", viewer: maxim, document: fixed(`{ organization(slug: "acme") { issue(number: 9) { identifier } } }`),
			want: []string{`"issue":null`}},
		{name: "a member creates one", viewer: maxim,
			document: onAcme(`mutation { createIssue(organizationID: "$org", input: {title: "Show pushes", priority: URGENT, status: TODO, estimate: M}) { identifier status priority estimate createdBy { displayName } version } }`),
			want:     []string{`"identifier":"ACME-1","status":"TODO","priority":"URGENT","estimate":"M","createdBy":{"displayName":"Max"},"version":1`}},
		{name: "no title", viewer: maxim, document: onAcme(`mutation { createIssue(organizationID: "$org", input: {title: " "}) { identifier } }`),
			wantCode: badUserInput, wantReason: "title.invalid"},
		{name: "an outsider learns nothing", viewer: nia, document: onAcme(`mutation { createIssue(organizationID: "$org", input: {title: "x"}) { identifier } }`),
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
	})
}
