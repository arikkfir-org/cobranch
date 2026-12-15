package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// oauthRequestOf is an app's request, as the tests record it.
func oauthRequestOf(at time.Time) auth.OAuthRequest {
	return auth.OAuthRequest{Client: auth.OAuthClient{ID: "https://app.example.com/client.json", Name: "Claude"},
		RedirectURI: "https://app.example.com/callback", State: "xyz", CodeChallenge: "challenge", Resource: "https://cobranch.example.com/mcp",
		ExpiresAt: at.Add(10 * time.Minute)}
}

// tradedGrant records an app's request, allows it in orgIDs and trades its code: the grant it made.
func tradedGrant(t *testing.T, s *AuthStore, principalID uuid.UUID, orgIDs []uuid.UUID, tokens []auth.IssuedOAuthToken) auth.OAuthGrant {
	t.Helper()
	ctx, r := context.Background(), oauthRequestOf(now)
	requestHash, codeHash := auth.Hash(uuid.NewString()), auth.Hash(uuid.NewString())
	if err := s.CreateOAuthRequest(ctx, requestHash, r); err != nil {
		t.Fatalf("CreateOAuthRequest() = %v", err)
	}
	if got, err := s.OAuthRequest(ctx, requestHash); err != nil || got.Client != r.Client || got.RedirectURI != r.RedirectURI || !got.ExpiresAt.Equal(r.ExpiresAt) {
		t.Fatalf("OAuthRequest() = %+v, %v, want the request", got, err)
	}
	approval := auth.OAuthApproval{PrincipalID: principalID, Access: auth.OAuthWrite, OrgIDs: orgIDs}
	if err := s.AllowOAuthRequest(ctx, requestHash, approval, codeHash, now.Add(time.Minute)); err != nil {
		t.Fatalf("AllowOAuthRequest() = %v", err)
	}
	if err := s.AllowOAuthRequest(ctx, requestHash, approval, auth.Hash("other"), now.Add(time.Minute)); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("AllowOAuthRequest() twice = %v, want ErrNotFound", err)
	}
	code, err := s.OAuthCode(ctx, codeHash)
	if err != nil || code.Approval.PrincipalID != principalID || code.Approval.Access != auth.OAuthWrite || !slices.Equal(code.Approval.OrgIDs, orgIDs) ||
		code.GrantID != uuid.Nil || code.Request.State != "xyz" {
		t.Fatalf("OAuthCode() = %+v, %v, want the approval, not traded", code, err)
	}
	grant := auth.OAuthGrant{ID: uuid.New(), PrincipalID: principalID, Client: r.Client, RedirectURI: r.RedirectURI, Access: auth.OAuthWrite,
		OrgIDs: orgIDs, Resource: r.Resource, CreatedAt: now}
	if err := s.TradeOAuthCode(ctx, codeHash, grant, tokens); err != nil {
		t.Fatalf("TradeOAuthCode() = %v", err)
	}
	if err := s.TradeOAuthCode(ctx, codeHash, auth.OAuthGrant{ID: uuid.New(), PrincipalID: principalID}, nil); !errors.Is(err, auth.ErrCodeTraded) {
		t.Errorf("TradeOAuthCode() twice = %v, want ErrCodeTraded", err)
	}
	return grant
}

func TestAuthStoreOAuth(t *testing.T) {
	t.Parallel()
	s, _ := authStore(t)
	ctx := context.Background()
	up := alice(t, s)
	access, refresh := auth.Hash("access"), auth.Hash("refresh")
	grant := tradedGrant(t, s, up.Principal.ID, []uuid.UUID{uuid.New()}, []auth.IssuedOAuthToken{
		{Hash: access, Kind: auth.OAuthAccessToken, ExpiresAt: now.Add(time.Hour)},
		{Hash: refresh, Kind: auth.OAuthRefreshToken, ExpiresAt: now.Add(auth.OAuthRefreshLifetime)},
	})
	token, user, err := s.OAuthToken(ctx, access)
	if err != nil || token.Kind != auth.OAuthAccessToken || token.Grant.ID != grant.ID || !slices.Equal(token.Grant.OrgIDs, grant.OrgIDs) ||
		token.Grant.Client != grant.Client || user.ID != up.Principal.ID {
		t.Fatalf("OAuthToken() = %+v, %+v, %v, want the access token of the grant", token, user, err)
	}
	if err := s.TouchCredential(ctx, grant.ID, auth.CredentialOAuth, now.Add(time.Minute)); err != nil {
		t.Fatalf("TouchCredential() = %v", err)
	}
	next := []auth.IssuedOAuthToken{{Hash: auth.Hash("refresh-2"), Kind: auth.OAuthRefreshToken, ExpiresAt: now.Add(auth.OAuthRefreshLifetime)}}
	if err := s.RefreshOAuthGrant(ctx, refresh, grant.ID, now.Add(time.Minute), next); err != nil {
		t.Fatalf("RefreshOAuthGrant() = %v", err)
	}
	if err := s.RefreshOAuthGrant(ctx, refresh, grant.ID, now.Add(time.Minute), nil); !errors.Is(err, auth.ErrTokenUsed) {
		t.Errorf("RefreshOAuthGrant() twice = %v, want ErrTokenUsed", err)
	}
	if token, _, err := s.OAuthToken(ctx, refresh); err != nil || !token.UsedAt.Equal(now.Add(time.Minute)) || !token.Grant.LastUsedAt.Equal(now.Add(time.Minute)) {
		t.Errorf("OAuthToken(used) = %+v, %v, want it used, and the grant too", token, err)
	}
	if err := s.EndOAuthGrant(ctx, uuid.New(), grant.ID); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("EndOAuthGrant() by another person = %v, want ErrNotFound", err)
	}
	if err := s.EndOAuthGrant(ctx, up.Principal.ID, grant.ID); err != nil {
		t.Fatalf("EndOAuthGrant() = %v", err)
	}
	if _, _, err := s.OAuthToken(ctx, auth.Hash("refresh-2")); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("OAuthToken() of an ended grant = %v, want ErrNotFound", err)
	}
	kinds := eventKinds(t, s.db.pool)
	if !slices.Equal(kinds[len(kinds)-2:], []string{"oauth.granted", "oauth.ended"}) {
		t.Errorf("events = %v, want the grant made, then ended", kinds)
	}
	if n := count(t, s.db.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'oauth_grants' AND principal_id = $1", up.Principal.ID); n != 2 {
		t.Errorf("%d audit rows of the grant name Alice, want 2: made and ended", n)
	}
}

// TestAuthStoreOAuthAccess records each access a person may allow an app, and refuses an app that runs the installation
// in picked organizations, since running it reaches them all.
func TestAuthStoreOAuthAccess(t *testing.T) {
	t.Parallel()
	s, _ := authStore(t)
	ctx := context.Background()
	up := alice(t, s)
	picked := []uuid.UUID{uuid.New()}
	tests := []struct {
		name    string
		access  auth.OAuthAccess
		orgIDs  []uuid.UUID
		refused bool
	}{
		{name: "read, in picked organizations", access: auth.OAuthRead, orgIDs: picked},
		{name: "write, everywhere", access: auth.OAuthWrite},
		{name: "run the installation", access: auth.OAuthAdminister},
		{name: "run the installation in picked organizations", access: auth.OAuthAdminister, orgIDs: picked, refused: true},
		{name: "an access that isn't one", access: "admin", refused: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requestHash, codeHash := auth.Hash(uuid.NewString()), auth.Hash(uuid.NewString())
			r := oauthRequestOf(now)
			if err := s.CreateOAuthRequest(ctx, requestHash, r); err != nil {
				t.Fatalf("CreateOAuthRequest() = %v", err)
			}
			approval := auth.OAuthApproval{PrincipalID: up.Principal.ID, Access: tt.access, OrgIDs: tt.orgIDs}
			err := s.AllowOAuthRequest(ctx, requestHash, approval, codeHash, now.Add(time.Minute))
			if (err != nil) != tt.refused {
				t.Fatalf("AllowOAuthRequest() = %v, want refused %t", err, tt.refused)
			}
			if tt.refused {
				return
			}
			access := auth.Hash(uuid.NewString())
			grant := auth.OAuthGrant{ID: uuid.New(), PrincipalID: up.Principal.ID, Client: r.Client, RedirectURI: r.RedirectURI, Access: tt.access,
				OrgIDs: tt.orgIDs, Resource: r.Resource, CreatedAt: now}
			if err := s.TradeOAuthCode(ctx, codeHash, grant, []auth.IssuedOAuthToken{{Hash: access, Kind: auth.OAuthAccessToken, ExpiresAt: now.Add(time.Hour)}}); err != nil {
				t.Fatalf("TradeOAuthCode() = %v", err)
			}
			if token, _, err := s.OAuthToken(ctx, access); err != nil || token.Grant.Access != tt.access || !slices.Equal(token.Grant.OrgIDs, tt.orgIDs) {
				t.Errorf("OAuthToken() = %+v, %v, want a grant of %s in %v", token.Grant, err, tt.access, tt.orgIDs)
			}
		})
	}
}

func TestAuthStoreDeleteExpiredOAuth(t *testing.T) {
	t.Parallel()
	s, _ := authStore(t)
	ctx := context.Background()
	up := alice(t, s)
	tradedGrant(t, s, up.Principal.ID, nil, []auth.IssuedOAuthToken{{Hash: auth.Hash("a"), Kind: auth.OAuthAccessToken, ExpiresAt: now.Add(time.Hour)}})
	waiting := auth.Hash("waiting")
	if err := s.CreateOAuthRequest(ctx, waiting, oauthRequestOf(now)); err != nil {
		t.Fatal(err)
	}
	if err := s.DenyOAuthRequest(ctx, waiting); err != nil {
		t.Fatalf("DenyOAuthRequest() = %v", err)
	}
	if err := s.DenyOAuthRequest(ctx, waiting); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("DenyOAuthRequest() twice = %v, want ErrNotFound", err)
	}
	deletedCount, err := s.DeleteExpiredOAuth(ctx, now.Add(2*time.Hour))
	if err != nil || deletedCount != 3 {
		t.Errorf("DeleteExpiredOAuth() = %d, %v; want 3: the code, the token and its grant", deletedCount, err)
	}
	if n := count(t, s.db.pool, "SELECT count(*) FROM oauth_grants WHERE principal_id = $1", up.Principal.ID); n != 0 {
		t.Errorf("%d grants left, want none", n)
	}
}
