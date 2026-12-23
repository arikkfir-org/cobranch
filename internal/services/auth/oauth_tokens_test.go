package auth_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
)

// allowed is a code the test's person gave the app, allowing access in orgIDs (nil for every organization).
func allowed(t *testing.T, s *auth.Service, person auth.Authentication, access auth.OAuthAccess, orgIDs []uuid.UUID) string {
	t.Helper()
	next, err := s.AnswerOAuth(context.Background(), person, authorized(t, s), auth.OAuthAnswer{Allow: true, Access: access, OrgIDs: orgIDs})
	if err != nil {
		t.Fatalf("AnswerOAuth() = %v", err)
	}
	return queryOf(t, next).Get("code")
}

// trade is the app's request for tokens for code.
func trade(code string) auth.TokenRequest {
	return auth.TokenRequest{GrantType: "authorization_code", ClientID: appID, Code: code, CodeVerifier: verifier, RedirectURI: callback, Resource: resource}
}

func TestTradeCode(t *testing.T) {
	tests := []struct {
		name     string
		change   func(*auth.TokenRequest)
		later    time.Duration
		wantCode string
	}{
		{name: "the app, with its verifier"},
		{name: "without a redirect or a resource", change: func(r *auth.TokenRequest) { r.RedirectURI, r.Resource = "", "" }},
		{name: "another app", change: func(r *auth.TokenRequest) { r.ClientID = "https://other.example.com/c.json" }, wantCode: "invalid_grant"},
		{name: "another verifier", change: func(r *auth.TokenRequest) { r.CodeVerifier = "another-verifier-of-forty-three-characters-000" }, wantCode: "invalid_grant"},
		{name: "another redirect", change: func(r *auth.TokenRequest) { r.RedirectURI = "https://app.example.com/other" }, wantCode: "invalid_grant"},
		{name: "another resource", change: func(r *auth.TokenRequest) { r.Resource = "https://elsewhere.example.com/mcp" }, wantCode: "invalid_target"},
		{name: "an unknown code", change: func(r *auth.TokenRequest) { r.Code = "nothing" }, wantCode: "invalid_grant"},
		{name: "a code past its minute", later: 2 * time.Minute, wantCode: "invalid_grant"},
		{name: "another grant type", change: func(r *auth.TokenRequest) { r.GrantType = "client_credentials" }, wantCode: "unsupported_grant_type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, store, person := newOAuthService(documents{appID: appDocument})
			in := trade(allowed(t, s, person, auth.OAuthRead, nil))
			if tt.change != nil {
				tt.change(&in)
			}
			s.SetClock(func() time.Time { return now.Add(tt.later) })
			set, err := s.Exchange(context.Background(), in)
			checkOAuthCode(t, err, tt.wantCode)
			if tt.wantCode != "" {
				return
			}
			got, err := s.Authenticate(context.Background(), set.AccessToken)
			grant := got.Credential.OAuth
			if err != nil || got.User.ID != person.User.ID || got.Credential.Kind != auth.CredentialOAuth || grant.Access != auth.OAuthRead ||
				grant.Client.Name != "Claude" || grant.Resource != resource || set.ExpiresIn != time.Hour {
				t.Errorf("the access token signs in %+v, %v", got, err)
			}
			if _, err := s.Exchange(context.Background(), in); !isOAuthCode(err, "invalid_grant") || len(store.OAuthRows.Ended) != 1 || store.OAuthRows.Ended[0] != grant.ID {
				t.Errorf("trading the code again = %v, ended %v; want invalid_grant and the grant ended", err, store.OAuthRows.Ended)
			}
			if _, err := s.Authenticate(context.Background(), set.AccessToken); !errors.Is(err, auth.ErrUnauthenticated) {
				t.Errorf("the access token of an ended grant = %v, want ErrUnauthenticated", err)
			}
		})
	}
}

// isOAuthCode reports whether err is an *OAuthError of code.
func isOAuthCode(err error, code string) bool {
	var oauthErr *auth.OAuthError
	return errors.As(err, &oauthErr) && oauthErr.Code == code
}

// checkOAuthCode checks that err is an *OAuthError of want, or nil for an empty want.
func checkOAuthCode(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" && err != nil || want != "" && !isOAuthCode(err, want) {
		t.Fatalf("Exchange() = %v, want %q", err, want)
	}
}

// tokens is a grant the test's person gave the app, and its first tokens.
func tokens(t *testing.T) (*auth.Service, *authtest.Store, auth.TokenSet) {
	t.Helper()
	s, store, person := newOAuthService(documents{appID: appDocument})
	set, err := s.Exchange(context.Background(), trade(allowed(t, s, person, auth.OAuthWrite, nil)))
	if err != nil {
		t.Fatalf("Exchange() = %v", err)
	}
	return s, store, set
}

func TestRefresh(t *testing.T) {
	tests := []struct {
		name      string
		token     func(auth.TokenSet) string
		clientID  string
		later     time.Duration
		wantCode  string
		wantEnded bool
	}{
		{name: "the refresh token", token: func(set auth.TokenSet) string { return set.RefreshToken }},
		{name: "by another app", token: func(set auth.TokenSet) string { return set.RefreshToken }, clientID: "https://other.example.com/c.json", wantCode: "invalid_grant"},
		{name: "the access token", token: func(set auth.TokenSet) string { return set.AccessToken }, wantCode: "invalid_grant"},
		{name: "past its 30 days", token: func(set auth.TokenSet) string { return set.RefreshToken }, later: 31 * 24 * time.Hour, wantCode: "invalid_grant"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, store, set := tokens(t)
			s.SetClock(func() time.Time { return now.Add(tt.later) })
			in := auth.TokenRequest{GrantType: "refresh_token", ClientID: appID, RefreshToken: tt.token(set)}
			if tt.clientID != "" {
				in.ClientID = tt.clientID
			}
			next, err := s.Exchange(context.Background(), in)
			checkOAuthCode(t, err, tt.wantCode)
			if tt.wantCode != "" {
				return
			}
			if next.RefreshToken == set.RefreshToken || next.AccessToken == set.AccessToken {
				t.Error("refreshing gave the same tokens again")
			}
			if _, err := s.Exchange(context.Background(), in); !isOAuthCode(err, "invalid_grant") || len(store.OAuthRows.Ended) != 1 {
				t.Errorf("the refresh token used again = %v, ended %v; want invalid_grant and the grant ended", err, store.OAuthRows.Ended)
			}
			if _, err := s.Authenticate(context.Background(), next.AccessToken); !errors.Is(err, auth.ErrUnauthenticated) {
				t.Errorf("an access token of the ended grant = %v, want ErrUnauthenticated", err)
			}
		})
	}
}

func TestRevokeOAuthAndExpiry(t *testing.T) {
	tests := []struct {
		name       string
		revoke     func(auth.TokenSet) (string, string)
		later      time.Duration
		wantActing bool
	}{
		{name: "nothing revoked, within the hour", wantActing: true},
		{name: "the access token, past its hour", later: time.Hour},
		{name: "the refresh token, by the app", revoke: func(set auth.TokenSet) (string, string) { return set.RefreshToken, appID }},
		{name: "the access token, by the app", revoke: func(set auth.TokenSet) (string, string) { return set.AccessToken, appID }},
		{name: "by another app: nothing", revoke: func(set auth.TokenSet) (string, string) { return set.RefreshToken, "https://other.example.com/c.json" }, wantActing: true},
		{name: "an unknown token: nothing", revoke: func(auth.TokenSet) (string, string) { return auth.NewSecret(auth.PrefixOAuthRefresh), appID }, wantActing: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _, set := tokens(t)
			if tt.revoke != nil {
				token, clientID := tt.revoke(set)
				if err := s.RevokeOAuth(context.Background(), token, clientID); err != nil {
					t.Fatalf("RevokeOAuth() = %v", err)
				}
			}
			s.SetClock(func() time.Time { return now.Add(tt.later) })
			_, err := s.Authenticate(context.Background(), set.AccessToken)
			if acting := err == nil; acting != tt.wantActing || (!acting && !errors.Is(err, auth.ErrUnauthenticated)) {
				t.Errorf("Authenticate() = %v, want acting %t", err, tt.wantActing)
			}
		})
	}
}

func TestDeleteExpiredOAuth(t *testing.T) {
	s, store, _ := tokens(t)
	s.SetClock(func() time.Time { return now.Add(2 * time.Hour) })
	if deletedCount, err := s.DeleteExpiredOAuth(context.Background()); err != nil || deletedCount != 2 {
		t.Errorf("an hour on: DeleteExpiredOAuth() = %d, %v; want the code and the access token", deletedCount, err)
	}
	s.SetClock(func() time.Time { return now.Add(31 * 24 * time.Hour) })
	if deletedCount, err := s.DeleteExpiredOAuth(context.Background()); err != nil || deletedCount != 2 || len(store.OAuthRows.Grants) != 0 {
		t.Errorf("a month on: DeleteExpiredOAuth() = %d, %v, %d grants left; want the refresh token and its grant", deletedCount, err, len(store.OAuthRows.Grants))
	}
}

func TestAppsManageNoSessionsOrTokens(t *testing.T) {
	s, _, set := tokens(t)
	app, err := s.Authenticate(context.Background(), set.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithViewer(context.Background(), app)
	if err := s.RevokeToken(ctx, app.User.ID, uuid.New()); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("RevokeToken() = %v, want ErrForbidden", err)
	}
	if err := s.Revoke(ctx, app.User.ID, uuid.New()); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("Revoke() = %v, want ErrForbidden", err)
	}
	if !slices.Contains(auth.OAuthReadPermissions, "repo.read") {
		t.Error("an app that reads reads no repository")
	}
}

func TestRefuseReadOnlyApps(t *testing.T) {
	app := func(access auth.OAuthAccess) context.Context {
		return auth.WithViewer(context.Background(), auth.Authentication{
			Credential: auth.Credential{Kind: auth.CredentialOAuth, OAuth: auth.OAuthGrant{Access: access}}})
	}
	tests := []struct {
		name    string
		ctx     context.Context
		wantErr error
	}{
		{name: "nobody signed in", ctx: context.Background()},
		{name: "a person signed in", ctx: auth.WithViewer(context.Background(), auth.Authentication{Session: auth.Session{ID: uuid.New()}})},
		{name: "a personal token", ctx: auth.WithViewer(context.Background(), auth.Authentication{Credential: auth.Credential{Kind: auth.CredentialPersonalToken}})},
		{name: "an app that reads and writes", ctx: app(auth.OAuthWrite)},
		{name: "an app that runs the installation", ctx: app(auth.OAuthAdminister)},
		{name: "an app that only reads", ctx: app(auth.OAuthRead), wantErr: auth.ErrReadOnlyApp},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := auth.RefuseReadOnlyApps(tt.ctx)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil) != (err == nil) {
				t.Fatalf("RefuseReadOnlyApps() = %v, want %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, auth.ErrForbidden) {
				t.Errorf("RefuseReadOnlyApps() = %v, want it to be ErrForbidden too", err)
			}
		})
	}
}
