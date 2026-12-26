package graphql

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/ast"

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
	runOrgCases(t, []orgCase{
		{name: "read", viewer: oliviaReviewing, document: fixed(`{ organization(slug: "acme") { slug } }`), want: []string{`"slug":"acme"`}},
		{name: "submit the review", viewer: oliviaReviewing, document: func(f *orgFixture) string {
			return `mutation { submitReview(repositoryID: "` + f.website.ID.String() + `", sha: "` + shaOf("c") + `", input: {state: APPROVED}) { state } }`
		}, want: []string{`"state":"APPROVED"`}},
		{name: "make a repository, as an Owner may", viewer: oliviaReviewing, document: func(f *orgFixture) string {
			return `mutation { createRepository(organizationID: "` + f.acme.ID.String() + `", input: {name: "Mine", slug: "mine"}) { slug } }`
		}, wantCode: forbidden, wantReason: "review.read_only"},
		{name: "change preferences", viewer: oliviaReviewing, document: fixed(`mutation { updatePreferences(input: {theme: DARK}) { theme } }`),
			wantCode: forbidden, wantReason: "review.read_only"},
	})
}

// TestReviewMutations holds reviewMutations to mutations that the schema has.
func TestReviewMutations(t *testing.T) {
	for _, name := range reviewMutations {
		if !slices.ContainsFunc(parsedSchema.Mutation.Fields, func(f *ast.FieldDefinition) bool { return f.Name == name }) {
			t.Errorf("the schema has no mutation %s", name)
		}
	}
}
