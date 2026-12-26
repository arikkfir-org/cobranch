package graphql

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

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
		{name: "append to its transcript", viewer: reviewing(working(1)), document: withScout(`mutation { appendTranscriptEntry(organizationID: "ACME", number: 1, input: {seq: 1, kind: INPUT, body: {text: "Review it"}}) { seq } }`),
			want: []string{`"appendTranscriptEntry":{"seq":1}`}},
		{name: "record its spend", viewer: reviewing(spending(1)), document: onProvider(true, func(*orgFixture) string {
			return `mutation { recordTaskSpend(input: {id: "` + uuid.NewString() + `", model: "a-model", inputTokens: 100000, outputTokens: 10000}) { spentUSD } }`
		}), want: []string{`"recordTaskSpend":{"spentUSD":"0.45"}`}},
	})
}

// reviewing is viewer, whose task is a review.
func reviewing(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		v := viewer(f)
		v.Credential.Task.IsReview = true
		return v
	}
}

// TestReviewMutations asks for every mutation of the schema with a review's token, which refuses all but reviewMutations:
// one added later is refused until it is listed.
func TestReviewMutations(t *testing.T) {
	f := newOrgFixture()
	reviewer := oliviaReviewing(f)
	for _, name := range reviewMutations {
		if parsedSchema.Mutation.Fields.ForName(name) == nil {
			t.Errorf("the schema has no mutation %s", name)
		}
	}
	for _, m := range parsedSchema.Mutation.Fields {
		body := f.query(reviewer, "mutation { "+selection(parsedSchema, m)+" }")
		if refused := strings.Contains(body, `"reason":"review.read_only"`); refused == slices.Contains(reviewMutations, m.Name) {
			t.Errorf("%s as a review: refused %t: %s", m.Name, refused, body)
		}
	}
}
