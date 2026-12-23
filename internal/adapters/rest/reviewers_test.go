package rest

import (
	"net/http"
	"net/http/httptest"
	"slices"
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

// reviewerPath is the path of Acme's reviewer that withReviewer adds.
func reviewerPath(f *orgFixture) string {
	return "/v1/orgs/acme/reviewers/" + f.withReviewer().ID.String()
}

func TestReadReviewersAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "list the organization's", viewer: olivia, method: "GET", path: func(f *orgFixture) string { f.withReviewer(); return "/v1/orgs/acme/reviewers" },
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[ReviewerList](t, body)
				if len(got.Reviewers) != 1 || got.Reviewers[0].Agent.DisplayName != "security" || !got.Reviewers[0].Required ||
					!slices.Equal(got.Reviewers[0].Takes, []string{"website"}) || got.Reviewers[0].CreatedByID == nil {
					t.Errorf("listed %s", body)
				}
			}},
		{name: "list them as a Member", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/reviewers"), wantStatus: 200},
		{name: "list them from outside", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/reviewers"), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "read one", viewer: olivia, method: "GET", path: reviewerPath, wantStatus: 200, wantHeader: http.Header{"Etag": []string{`"2"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[Reviewer](t, body); !slices.Equal(got.Repositories, []string{"!web-legacy"}) || !slices.Equal(got.Include, []string{"REVIEW.md"}) {
					t.Errorf("read %s", body)
				}
			}},
		{name: "read one the caller holds", viewer: olivia, method: "GET", path: reviewerPath, header: http.Header{"If-None-Match": []string{`"2"`}}, wantStatus: 304},
		{name: "read one that isn't", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/reviewers/" + uuid.NewString()), wantStatus: 404,
			wantCode: "reviewer.not_found"},
		{name: "the repository's, of both levels", viewer: olivia, method: "GET",
			path: func(f *orgFixture) string { f.withReviewer(); return "/v1/orgs/acme/repos/website/reviewers" }, wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[RepositoryReviewerList](t, body).Reviewers
				if len(got) != 2 || got[0].Level != "organization" || got[0].ReviewerID == nil || got[0].Line != nil || !got[0].Required ||
					got[1].Level != "repository" || got[1].Line == nil || *got[1].Line != 4 || got[1].Repositories != nil ||
					got[1].Agent == nil || got[1].Agent.DisplayName != "style" || !slices.Equal(got[1].Paths, []string{"web/**"}) {
					t.Errorf("listed %s", body)
				}
			}},
		{name: "the repository's from outside", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/reviewers"), wantStatus: 404},
	})
}

func TestCreateReviewersAPI(t *testing.T) {
	t.Parallel()
	security := `{"agent":"Security","required":true,"repositories":["!web-legacy"],"instructions":"Look for secrets."}`
	runOrgCases(t, []orgCase{
		{name: "add one", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/reviewers"), body: security, wantStatus: 201,
			checkAnswer: func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[Reviewer](t, rec.Body.Bytes())
				if got.Agent.DisplayName != "security" || !got.Required || !slices.Equal(got.Branches, []string{"**"}) || len(got.Include) != 0 ||
					got.MaxDiffLines != reviewers.DefaultMaxDiffLines || got.Instructions != "Look for secrets." || !slices.Equal(got.Takes, []string{"website"}) {
					t.Errorf("created %s", rec.Body)
				}
				if tag, at := rec.Header().Get("Etag"), rec.Header().Get("Location"); tag != `"1"` || !strings.HasSuffix(at, "/orgs/acme/reviewers/"+got.Id.String()) {
					t.Errorf("Etag %q, Location %q", tag, at)
				}
			}},
		{name: "add one as a Member", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/reviewers"), body: security, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "add one from outside", viewer: nia, method: "POST", path: fixed("/v1/orgs/acme/reviewers"), body: security, wantStatus: 404,
			wantCode: "organization.not_found"},
		{name: "add one of an agent the organization hasn't", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/reviewers"), body: `{"agent":"lint"}`,
			wantStatus: 400, wantCode: "reviewer.agent_invalid"},
		{name: "add one of an empty list", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/reviewers"), body: `{"agent":"style","branches":[]}`,
			wantStatus: 400, wantCode: "reviewer.branches_invalid"},
		{name: "add one that reads no lines", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/reviewers"), body: `{"agent":"style","maxDiffLines":0}`,
			wantStatus: 400, wantCode: "reviewer.maxDiffLines_invalid"},
	})
}

func TestChangeReviewersAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "change one", viewer: olivia, method: "PATCH", path: reviewerPath, header: mergePatchAt(`"2"`),
			body: `{"agent":"style","required":false,"repositories":null,"include":null,"maxDiffLines":800}`, wantStatus: 200,
			wantHeader: http.Header{"Etag": []string{`"3"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[Reviewer](t, body)
				if got.Agent.DisplayName != "style" || got.Required || !slices.Equal(got.Repositories, []string{"**"}) || len(got.Include) != 0 ||
					got.MaxDiffLines != 800 || !slices.Equal(got.Takes, []string{"website"}) {
					t.Errorf("changed %s", body)
				}
			}},
		{name: "change one, keeping what it leaves out", viewer: olivia, method: "PATCH", path: reviewerPath, header: mergePatchAt("*"),
			body: `{"branches":["main"]}`, wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[Reviewer](t, body); !got.Required || !slices.Equal(got.Branches, []string{"main"}) || !slices.Equal(got.Include, []string{"REVIEW.md"}) {
					t.Errorf("changed %s", body)
				}
			}},
		{name: "change one without If-Match", viewer: olivia, method: "PATCH", path: reviewerPath, header: mergePatch, body: `{"required":false}`,
			wantStatus: 428, wantCode: "precondition.required"},
		{name: "change one that changed", viewer: olivia, method: "PATCH", path: reviewerPath, header: mergePatchAt(`"1"`), body: `{"required":false}`,
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "change one as a Member", viewer: maxim, method: "PATCH", path: reviewerPath, header: mergePatchAt("*"), body: `{"required":false}`,
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "delete one", viewer: olivia, method: "DELETE", path: reviewerPath, header: ifMatchHeader(`"2"`), wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if len(f.reviewerStore.Reviewers) != 0 {
					t.Errorf("kept %v", f.reviewerStore.Reviewers)
				}
			}},
		{name: "delete one without If-Match", viewer: olivia, method: "DELETE", path: reviewerPath, wantStatus: 428, wantCode: "precondition.required"},
		{name: "delete one that isn't", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme/reviewers/" + uuid.NewString()), header: ifMatchHeader("*"),
			wantStatus: 404, wantCode: "reviewer.not_found"},
	})
}
