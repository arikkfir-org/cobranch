package rest

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"

	contract "cobranch.dev/api"
	"cobranch.dev/internal/services/auth"
)

// oliviaReviewing is Olivia, an Owner, as the token of a review task that names her its assigner, as Cobranch's reviews
// name their agent.
func oliviaReviewing(f *orgFixture) *auth.Authentication {
	v := f.olivia
	v.Session, v.Credential = auth.Session{}, auth.Credential{Kind: auth.CredentialTaskToken, PrincipalID: v.User.ID,
		Task: auth.TaskGrant{ID: uuid.New(), OrgID: f.acme.ID, AssignerID: v.User.ID, IsReview: true, AtCommit: true}}
	return &v
}

func TestReviewTokens(t *testing.T) {
	t.Parallel()
	threadsPath := "/v1/orgs/acme/repos/website/branches/feature%2Flogin/chat/threads"
	runOrgCases(t, []orgCase{
		{name: "read", viewer: oliviaReviewing, method: http.MethodGet, path: fixed("/v1/orgs/acme/repos/website"), wantStatus: 200},
		{name: "submit the review", viewer: oliviaReviewing, method: http.MethodPost, path: fixed(reviewsPath), body: `{"state":"approved"}`, wantStatus: 201},
		{name: "comment", viewer: oliviaReviewing, method: http.MethodPost, path: fixed(threadsPath), body: `{"body":"Why a map?"}`, wantStatus: 201},
		{name: "change the repository, as an Owner may", viewer: oliviaReviewing, method: http.MethodPatch, path: fixed("/v1/orgs/acme/repos/website"),
			body: `{"description":"Mine"}`, header: http.Header{"If-Match": {"*"}}, wantStatus: 403, wantCode: "review.read_only"},
	})
}

// TestReviewTokensChangeNothingElse asks every change of the REST API as a review: each is refused before its handler
// runs, but for those in reviewsReach, so an operation added to the API is refused until it is listed there.
func TestReviewTokensChangeNothingElse(t *testing.T) {
	t.Parallel()
	spec, err := contract.REST()
	if err != nil {
		t.Fatal(err)
	}
	f := newOrgFixture(t)
	var reached []string
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if method == http.MethodGet || method == http.MethodHead {
				continue
			}
			rec := f.callWith(oliviaReviewing(f), method, BaseURL+filled(path, slices.Concat(item.Parameters, op.Parameters))+"?name=a.txt", `{}`,
				http.Header{"If-Match": {"*"}, "Cobranch-Upload-Password": {"unknown"}})
			if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "review.read_only") {
				continue
			}
			reached = append(reached, op.OperationID)
			if !slices.Contains(reviewsReach, op.OperationID) {
				t.Errorf("%s answered a review %d: %s", op.OperationID, rec.Code, rec.Body)
			}
		}
	}
	if len(reached) != len(reviewsReach) {
		t.Errorf("a review reaches %v, want %v", reached, reviewsReach)
	}
}

// filled is path with a value of its type for each of its parameters.
func filled(path string, parameters openapi3.Parameters) string {
	return regexp.MustCompile(`\{\w+\}`).ReplaceAllStringFunc(path, func(name string) string {
		p := parameters.GetByInAndName("path", strings.Trim(name, "{}"))
		switch {
		case p == nil || p.Schema == nil:
			return "acme"
		case p.Schema.Value.Format == "uuid":
			return "00000000-0000-7000-8000-000000000999"
		case p.Schema.Value.Type.Is("integer"):
			return "1"
		}
		return "acme"
	})
}
