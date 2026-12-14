package graphql

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/reviewers"
	"cobranch.dev/internal/services/reviewers/reviewerstest"
)

// setUpReviewers gives the fixture the reviewers' service, on a store that sees the organizations', where Acme has
// agents security and style of its own and website declares a reviewer of style in its main /cobranch.yaml.
func (f *orgFixture) setUpReviewers(store *orgstest.Store) {
	f.reviewerStore = reviewerstest.NewStore(store)
	f.reviewerStore.Slugs[f.website.ID] = "website"
	f.reviewerStore.OrgAgents[f.acme.ID] = []agents.Principal{{ID: uuid.New(), DisplayName: "security", Username: "security"}, {ID: uuid.New(), DisplayName: "style", Username: "style"}}
	f.reviewerStore.Declared[f.website.ID] = []reviewers.Declared{{Agent: "style", Line: 4,
		Rules: reviewers.Rules{Branches: []string{"**"}, Paths: []string{"web/**"}, Include: []string{}, MaxDiffLines: reviewers.DefaultMaxDiffLines}}}
	f.reviewers = reviewers.NewService(f.reviewerStore, auth.NewAuthorizer(store))
}

// withReviewer adds Acme's required reviewer of security, at version 2, to every repository but web-legacy, and
// returns it.
func (f *orgFixture) withReviewer() reviewers.Reviewer {
	r := reviewers.Reviewer{ID: uuid.New(), OrgID: f.acme.ID, Agent: f.reviewerStore.OrgAgents[f.acme.ID][0], Required: true,
		Rules: reviewers.Rules{Repositories: []string{"!web-legacy"}, Branches: []string{"**"}, Paths: []string{"**"}, Include: []string{"REVIEW.md"},
			MaxDiffLines: reviewers.DefaultMaxDiffLines},
		Version: 2, CreatedBy: f.olivia.User.ID, CreatedAt: now, UpdatedBy: f.olivia.User.ID, UpdatedAt: now}
	f.reviewerStore.Add(r)
	return r
}

// onReviewer is a mutation of field on the fixture's reviewer, with args after its IDs and selection after them.
func onReviewer(field, args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		return `mutation { ` + field + `(organizationID: "` + f.acme.ID.String() + `", id: "` + f.withReviewer().ID.String() + `"` + args + `)` + selection + ` }`
	}
}

// createReviewer is a mutation that adds a reviewer to Acme with input, answering what selection picks.
func createReviewer(input, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		return `mutation { createReviewer(organizationID: "` + f.acme.ID.String() + `", input: ` + input + `) ` + selection + ` }`
	}
}

func TestReadReviewers(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "the organization's and the repository's", viewer: olivia, document: func(f *orgFixture) string {
			f.withReviewer()
			return `{ organization(slug: "acme") { reviewers { agent { displayName } required repositories include takes version }` +
				` repository(slug: "website") { reviewers { level agentName agent { displayName } required line repositories paths } } } }`
		}, want: []string{
			`"reviewers":[{"agent":{"displayName":"security"},"required":true,"repositories":["!web-legacy"],"include":["REVIEW.md"],"takes":["website"],"version":2}]`,
			`{"level":"ORGANIZATION","agentName":"security","agent":{"displayName":"security"},"required":true,"line":null,"repositories":["!web-legacy"],"paths":["**"]}`,
			`{"level":"REPOSITORY","agentName":"style","agent":{"displayName":"style"},"required":false,"line":4,"repositories":null,"paths":["web/**"]}`}},
		{name: "the organization's from outside", viewer: nia, document: func(f *orgFixture) string {
			f.withReviewer()
			return `{ organization(slug: "acme") { reviewers { id } } }`
		}, want: []string{`"organization":null`}},
	})
}

func TestChangeReviewers(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "add one", viewer: olivia, document: createReviewer(`{agent: "Security", required: true, branches: ["main", "release/**"]}`,
			`{ agent { displayName } required repositories branches include maxDiffLines takes version }`),
			want: []string{`"agent":{"displayName":"security"},"required":true,"repositories":["**"],"branches":["main","release/**"],"include":[],` +
				`"maxDiffLines":5000,"takes":["website"],"version":1`}},
		{name: "add one as a Member", viewer: maxim, document: createReviewer(`{agent: "security"}`, `{ id }`), wantCode: forbidden},
		{name: "add one of an agent the organization hasn't", viewer: olivia, document: createReviewer(`{agent: "lint"}`, `{ id }`),
			wantCode: "BAD_USER_INPUT", wantReason: "reviewer.agent_invalid"},
		{name: "change one", viewer: olivia,
			document: onReviewer("updateReviewer", `, input: {required: false, repositories: null, maxDiffLines: 800}, expectedVersion: 2`,
				` { required repositories include maxDiffLines version }`),
			want: []string{`"required":false,"repositories":["**"],"include":["REVIEW.md"],"maxDiffLines":800,"version":3`}},
		{name: "change one that changed", viewer: olivia, document: onReviewer("updateReviewer", `, input: {required: false}, expectedVersion: 1`, ` { version }`),
			wantCode: conflict, wantReason: "precondition.failed"},
		{name: "change one to read no lines", viewer: olivia, document: onReviewer("updateReviewer", `, input: {maxDiffLines: 0}`, ` { version }`),
			wantCode: "BAD_USER_INPUT", wantReason: "reviewer.maxDiffLines_invalid"},
		{name: "delete one", viewer: olivia, document: onReviewer("deleteReviewer", `, expectedVersion: 2`, ``), want: []string{`"deleteReviewer":true`},
			check: func(t *testing.T, f *orgFixture, _ string) {
				if len(f.reviewerStore.Reviewers) != 0 {
					t.Errorf("reviewers = %v, want none", f.reviewerStore.Reviewers)
				}
			}},
		{name: "delete one that isn't", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { deleteReviewer(organizationID: "` + f.acme.ID.String() + `", id: "` + uuid.NewString() + `") }`
		}, wantCode: notFound, wantReason: "reviewer.not_found"},
		{name: "delete one as a Member", viewer: maxim, document: onReviewer("deleteReviewer", ``, ``), wantCode: forbidden,
			check: func(t *testing.T, f *orgFixture, body string) {
				if len(f.reviewerStore.Reviewers) != 1 || strings.Contains(body, `"deleteReviewer":true`) {
					t.Errorf("reviewers = %v, body %s", f.reviewerStore.Reviewers, body)
				}
			}},
	})
}
