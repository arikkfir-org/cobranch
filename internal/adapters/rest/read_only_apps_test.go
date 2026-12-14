package rest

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
		return func(f *orgFixture) string { return "/v1/me/invitations/" + f.invitation.ID.String() + "/" + answer }
	}
	runOrgCases(t, []orgCase{
		{name: "read as an app that only reads", viewer: reading(maxim), method: "GET", path: fixed("/v1/orgs/acme"), wantStatus: 200},
		{name: "leave as an app that only reads", viewer: reading(maxim), method: "POST", path: fixed("/v1/orgs/acme/leave"),
			wantStatus: 403, wantCode: "app.read_only"},
		{name: "accept an invitation as an app that only reads", viewer: reading(nia), method: "POST", path: invitation("accept"),
			wantStatus: 403, wantCode: "app.read_only"},
		{name: "decline an invitation as an app that only reads", viewer: reading(nia), method: "POST", path: invitation("decline"),
			wantStatus: 403, wantCode: "app.read_only"},
		{name: "ask to join as an app that only reads", viewer: reading(nia), method: "POST", path: fixed("/v1/orgs/acme/join-requests"), body: `{}`,
			wantStatus: 403, wantCode: "app.read_only"},
		{name: "post in a conversation as an app that only reads", viewer: reading(maxim), method: "POST", path: fixed("/v1/orgs/acme/conversation/threads"),
			body: `{"body":"hi"}`, wantStatus: 403, wantCode: "app.read_only"},
		{name: "accept an invitation as an app that writes", viewer: writing(nia), method: "POST", path: invitation("accept"), wantStatus: 200},
		{name: "invite as an app that writes", viewer: writing(olivia), method: "POST", path: fixed("/v1/orgs/acme/invitations"),
			body: `{"email":"new@example.com"}`, wantStatus: 201},
	})
}
