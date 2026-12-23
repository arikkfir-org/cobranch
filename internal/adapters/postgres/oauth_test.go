package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
)

// oauthRequestOf is an app's request, as the tests record it.
func oauthRequestOf(at time.Time) auth.OAuthRequest {
	return auth.OAuthRequest{Client: auth.OAuthClient{ID: "https://app.example.com/client.json", Name: "Claude"},
		RedirectURI: "https://app.example.com/callback", State: "xyz", CodeChallenge: "challenge", Resource: "https://cobranch.example.com/mcp",
		ExpiresAt: at.Add(10 * time.Minute)}
}

// tradedGrant records an app's request, allows it in orgIDs and trades its code: the grant it made.
func tradedGrant(ctx context.Context, t *testing.T, s *AuthStore, principalID uuid.UUID, orgIDs []uuid.UUID, tokens []auth.IssuedOAuthToken) auth.OAuthGrant {
	t.Helper()
	r := oauthRequestOf(now)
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
	grant := tradedGrant(ctx, t, s, up.Principal.ID, []uuid.UUID{uuid.New()}, []auth.IssuedOAuthToken{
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
	tradedGrant(ctx, t, s, up.Principal.ID, nil, []auth.IssuedOAuthToken{{Hash: auth.Hash("a"), Kind: auth.OAuthAccessToken, ExpiresAt: now.Add(time.Hour)}})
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

// TestConnectedApps checks a person's list of the apps they let in, and an organization's: Max's apps reach Acme when
// they reach every organization of his or name it, and a grant that names organizations names Acme alone there; Nia's
// app reaches every organization of hers, none of them Acme. Every user signUp makes is called Alice.
func TestConnectedApps(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	auths := NewAuthStore(f.pool)
	ctx := context.Background()
	elsewhere := uuid.New()
	everywhere := tradedGrant(ctx, t, auths, f.max, nil, nil)
	picked := tradedGrant(ctx, t, auths, f.max, []uuid.UUID{f.acme.ID, elsewhere}, nil)
	tradedGrant(ctx, t, auths, f.max, []uuid.UUID{elsewhere}, nil)
	tradedGrant(ctx, t, auths, f.nia, nil, nil)
	mine, err := auths.OAuthGrants(ctx, f.max)
	if err != nil || len(mine) != 3 || mine[0].Client.Name != "Claude" {
		t.Fatalf("OAuthGrants(Max) = %+v, %v, want his three grants", mine, err)
	}
	if i := slices.IndexFunc(mine, func(g auth.OAuthGrant) bool { return g.ID == picked.ID }); i < 0 || !slices.Equal(mine[i].OrgIDs, []uuid.UUID{f.acme.ID, elsewhere}) {
		t.Errorf("OAuthGrants(Max) = %+v, want the grant naming both organizations he picked", mine)
	}
	apps, err := f.s.ConnectedApps(ctx, f.acme.ID)
	if err != nil {
		t.Fatalf("ConnectedApps() = %v", err)
	}
	var got []string
	for _, a := range apps {
		got = append(got, fmt.Sprintf("%s %q %s %v", a.Person.DisplayName, a.Person.Username, a.Grant.ID, a.Grant.OrgIDs))
	}
	var username string
	must(t, f.pool.QueryRow(ctx, `SELECT username FROM principals WHERE id = $1`, f.max).Scan(&username))
	want := []string{
		fmt.Sprintf("Alice %q %s %v", username, picked.ID, []uuid.UUID{f.acme.ID}),
		fmt.Sprintf("Alice %q %s %v", username, everywhere.ID, []uuid.UUID(nil)),
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("ConnectedApps(Acme) = %v, want %v", got, want)
	}
}

// TestEventsNameTheApp checks that an event records the app its actor acted through: one whose token the request
// comes with as the actor, and none for an actor the request doesn't act as.
func TestEventsNameTheApp(t *testing.T) {
	t.Parallel()
	s, pool := authStore(t)
	up := alice(t, s)
	claude := auth.OAuthClient{ID: "https://claude.ai/oauth/mcp-oauth-client-metadata", Name: "Claude"}
	app := auth.Authentication{User: auth.User{Principal: up.Principal}, Credential: auth.Credential{Kind: auth.CredentialOAuth, PrincipalID: up.Principal.ID,
		OAuth: auth.OAuthGrant{Client: claude}}}
	tests := []struct {
		name    string
		ctx     context.Context
		actorID uuid.UUID
		want    string
	}{
		{name: "the person, through the app", ctx: auth.WithViewer(context.Background(), app), actorID: up.Principal.ID, want: claude.ID + " Claude"},
		{name: "Cobranch, on the app's request", ctx: auth.WithViewer(context.Background(), app), actorID: auth.CobranchID, want: " "},
		{name: "the person, from a session", ctx: auth.WithViewer(context.Background(), auth.Authentication{User: auth.User{Principal: up.Principal}}),
			actorID: up.Principal.ID, want: " "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			subjectID := uuid.New()
			err := s.transact(tt.ctx, "recording", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
				return event(ctx, q, tt.actorID, "test.recorded", subjectID, nil)
			})
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if err := pool.QueryRow(context.Background(), "SELECT coalesce(client_id, '') || ' ' || coalesce(client_name, '') FROM events WHERE subject_id = $1",
				subjectID).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("the event names app %q, want %q", got, tt.want)
			}
		})
	}
}
