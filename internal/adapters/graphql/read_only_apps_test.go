package graphql

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// signedInApp is v signed in with the token of Claude, an app v let do access in every organization of theirs.
func signedInApp(v auth.Authentication, access auth.OAuthAccess) *auth.Authentication {
	grant := auth.OAuthGrant{ID: uuid.New(), PrincipalID: v.User.ID, Access: access,
		Client: auth.OAuthClient{ID: "https://claude.ai/oauth/mcp-oauth-client-metadata", Name: "Claude"}}
	v.Session, v.Credential = auth.Session{}, auth.Credential{ID: grant.ID, Kind: auth.CredentialOAuth, PrincipalID: v.User.ID, OAuth: grant}
	return &v
}

func TestReadOnlyApps(t *testing.T) {
	reading := func(v func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
		return func(f *orgFixture) *auth.Authentication { return signedInApp(*v(f), auth.OAuthRead) }
	}
	writing := func(v func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
		return func(f *orgFixture) *auth.Authentication { return signedInApp(*v(f), auth.OAuthWrite) }
	}
	invitation := func(answer string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { ` + answer + `(id: "` + f.invitation.ID.String() + `") { __typename } }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "read as an app that only reads", viewer: reading(maxim), document: fixed(`{ organization(slug: "acme") { slug } }`),
			want: []string{`"slug":"acme"`}},
		{name: "leave as an app that only reads", viewer: reading(maxim), document: func(f *orgFixture) string {
			return `mutation { leaveOrganization(id: "` + f.acme.ID.String() + `") }`
		}, wantCode: forbidden, wantReason: "app.read_only"},
		{name: "accept an invitation as an app that only reads", viewer: reading(nia), document: invitation("acceptInvitation"),
			wantCode: forbidden, wantReason: "app.read_only"},
		{name: "decline an invitation as an app that only reads", viewer: reading(nia), document: fixed(`mutation { declineInvitation(id: "` + uuid.NewString() + `") }`),
			wantCode: forbidden, wantReason: "app.read_only"},
		{name: "ask to join as an app that only reads", viewer: reading(nia), document: fixed(`mutation { requestToJoin(slug: "acme") { id } }`),
			wantCode: forbidden, wantReason: "app.read_only"},
		{name: "change preferences as an app that only reads", viewer: reading(maxim), document: fixed(`mutation { updatePreferences(input: {theme: DARK}) { theme } }`),
			wantCode: forbidden, wantReason: "app.read_only"},
		{name: "accept an invitation as an app that writes", viewer: writing(nia), document: invitation("acceptInvitation"), want: []string{`"__typename":"Organization"`}},
	})
}
