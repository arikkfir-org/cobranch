package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// The OAuth rows (db/migrations/00112_oauth.sql) belong to a person, not to an organization: a grant may reach several.

// CreateOAuthRequest records an app's authorization request, under its token's hash.
func (s *AuthStore) CreateOAuthRequest(ctx context.Context, requestHash []byte, r auth.OAuthRequest) error {
	err := s.db.Everywhere(signingIn).InsertOAuthRequest(ctx, queries.InsertOAuthRequestParams{
		RequestHash: requestHash, ClientID: r.Client.ID, ClientName: r.Client.Name, RedirectURI: r.RedirectURI, State: r.State,
		CodeChallenge: r.CodeChallenge, Resource: r.Resource, ExpiresAt: r.ExpiresAt,
	})
	if err != nil {
		return fmt.Errorf("inserting the authorization request: %w", err)
	}
	return nil
}

// oauthRequest is the domain's view of an oauth_authorizations row's request.
func oauthRequest(row queries.OauthAuthorization) auth.OAuthRequest {
	return auth.OAuthRequest{Client: auth.OAuthClient{ID: row.ClientID, Name: row.ClientName}, RedirectURI: row.RedirectURI,
		State: row.State, CodeChallenge: row.CodeChallenge, Resource: row.Resource, ExpiresAt: row.ExpiresAt}
}

// OAuthRequest reads an authorization request that waits for its person's answer.
func (s *AuthStore) OAuthRequest(ctx context.Context, requestHash []byte) (auth.OAuthRequest, error) {
	row, err := s.db.Everywhere(signingIn).OAuthRequest(ctx, requestHash)
	if err != nil {
		return auth.OAuthRequest{}, wrap("reading the authorization request", err)
	}
	return oauthRequest(row), nil
}

// AllowOAuthRequest records a person's yes to a request that waits for one, with its code's hash and expiry.
func (s *AuthStore) AllowOAuthRequest(ctx context.Context, requestHash []byte, approval auth.OAuthApproval, codeHash []byte, codeExpiresAt time.Time) error {
	access := string(approval.Access)
	allowedCount, err := s.db.Everywhere(signingIn).AllowOAuthRequest(ctx, queries.AllowOAuthRequestParams{
		PrincipalID: &approval.PrincipalID, Access: &access, OrgIDs: approval.OrgIDs, CodeHash: codeHash, ExpiresAt: codeExpiresAt,
		RequestHash: requestHash,
	})
	if err != nil {
		return fmt.Errorf("recording the approval: %w", err)
	}
	if allowedCount == 0 {
		return auth.ErrNotFound
	}
	return nil
}

// DenyOAuthRequest deletes a request its person refused.
func (s *AuthStore) DenyOAuthRequest(ctx context.Context, requestHash []byte) error {
	deletedCount, err := s.db.Everywhere(signingIn).DeleteOAuthRequest(ctx, requestHash)
	if err != nil {
		return fmt.Errorf("deleting the authorization request: %w", err)
	}
	if deletedCount == 0 {
		return auth.ErrNotFound
	}
	return nil
}

// OAuthCode reads the authorization a code was given for.
func (s *AuthStore) OAuthCode(ctx context.Context, codeHash []byte) (auth.OAuthCode, error) {
	row, err := s.db.Everywhere(signingIn).OAuthCode(ctx, codeHash)
	if err != nil {
		return auth.OAuthCode{}, wrap("reading the code", err)
	}
	code := auth.OAuthCode{Request: oauthRequest(row), GrantID: orNil(row.GrantID), ExpiresAt: row.ExpiresAt,
		Approval: auth.OAuthApproval{PrincipalID: orNil(row.PrincipalID), OrgIDs: row.OrgIDs}}
	if row.Access != nil {
		code.Approval.Access = auth.OAuthAccess(*row.Access)
	}
	return code, nil
}

// TradeOAuthCode makes grant, with its tokens, for a code, as its person: once.
func (s *AuthStore) TradeOAuthCode(ctx context.Context, codeHash []byte, grant auth.OAuthGrant, tokens []auth.IssuedOAuthToken) error {
	return s.transact(ctx, "granting the app", grant.PrincipalID, func(ctx context.Context, q *queries.Queries) error {
		tradedCount, err := q.TradeOAuthCode(ctx, &grant.ID, codeHash)
		if err != nil {
			return fmt.Errorf("marking the code traded: %w", err)
		}
		if tradedCount == 0 {
			return auth.ErrCodeTraded
		}
		if err := q.InsertOAuthGrant(ctx, queries.InsertOAuthGrantParams{
			ID: grant.ID, PrincipalID: grant.PrincipalID, ClientID: grant.Client.ID, ClientName: grant.Client.Name,
			RedirectURI: grant.RedirectURI, Access: string(grant.Access), OrgIDs: grant.OrgIDs, Resource: grant.Resource,
			CreatedAt: grant.CreatedAt,
		}); err != nil {
			return fmt.Errorf("inserting the grant: %w", err)
		}
		if err := insertOAuthTokens(ctx, q, grant.ID, tokens); err != nil {
			return err
		}
		return event(ctx, q, grant.PrincipalID, "oauth.granted", grant.ID,
			map[string]any{"client": grant.Client.ID, "access": grant.Access, "organizations": grant.OrgIDs})
	})
}

// insertOAuthTokens records tokens of grant grantID.
func insertOAuthTokens(ctx context.Context, q *queries.Queries, grantID uuid.UUID, tokens []auth.IssuedOAuthToken) error {
	for _, t := range tokens {
		if err := q.InsertOAuthToken(ctx, queries.InsertOAuthTokenParams{
			TokenHash: t.Hash, GrantID: grantID, Kind: string(t.Kind), ExpiresAt: t.ExpiresAt,
		}); err != nil {
			return fmt.Errorf("inserting the %s token: %w", t.Kind, err)
		}
	}
	return nil
}

// OAuthToken reads an app's token, with its grant and the grant's person.
func (s *AuthStore) OAuthToken(ctx context.Context, tokenHash []byte) (auth.OAuthToken, auth.User, error) {
	row, err := s.db.Everywhere(authenticating).OAuthToken(ctx, tokenHash)
	if err != nil {
		return auth.OAuthToken{}, auth.User{}, wrap("reading the app's token", err)
	}
	token := auth.OAuthToken{Kind: auth.OAuthTokenKind(row.OauthToken.Kind), ExpiresAt: row.OauthToken.ExpiresAt,
		UsedAt: orZero(row.OauthToken.UsedAt), Grant: oauthGrant(row.OauthGrant)}
	u, err := s.user(ctx, row.Principal)
	if err != nil {
		return auth.OAuthToken{}, auth.User{}, err
	}
	return token, u, nil
}

// OAuthGrant reads an app's grant while it lasts, with its person, or auth.ErrNotFound.
func (s *AuthStore) OAuthGrant(ctx context.Context, id uuid.UUID) (auth.OAuthGrant, auth.User, error) {
	row, err := s.db.Everywhere(authenticating).OAuthGrantByID(ctx, id)
	if err != nil {
		return auth.OAuthGrant{}, auth.User{}, wrap("reading the app's grant", err)
	}
	u, err := s.user(ctx, row.Principal)
	if err != nil {
		return auth.OAuthGrant{}, auth.User{}, err
	}
	return oauthGrant(row.OauthGrant), u, nil
}

// oauthGrant is the domain's view of an oauth_grants row.
func oauthGrant(g queries.OauthGrant) auth.OAuthGrant {
	return auth.OAuthGrant{ID: g.ID, PrincipalID: g.PrincipalID, Client: auth.OAuthClient{ID: g.ClientID, Name: g.ClientName},
		RedirectURI: g.RedirectURI, Access: auth.OAuthAccess(g.Access), OrgIDs: g.OrgIDs, Resource: g.Resource,
		CreatedAt: g.CreatedAt, LastUsedAt: orZero(g.LastUsedAt)}
}

// OAuthGrants lists the grants principalID gave apps, newest first.
func (s *AuthStore) OAuthGrants(ctx context.Context, principalID uuid.UUID) ([]auth.OAuthGrant, error) {
	rows, err := s.db.Everywhere(personal).OAuthGrantsOf(ctx, principalID)
	if err != nil {
		return nil, fmt.Errorf("listing the grants: %w", err)
	}
	grants := make([]auth.OAuthGrant, 0, len(rows))
	for _, g := range rows {
		grants = append(grants, oauthGrant(g))
	}
	return grants, nil
}

// RefreshOAuthGrant marks a refresh token used and gives its grant new tokens, once.
func (s *AuthStore) RefreshOAuthGrant(ctx context.Context, tokenHash []byte, grantID uuid.UUID, usedAt time.Time, tokens []auth.IssuedOAuthToken) error {
	return s.db.Everywhere(signingIn).Transact(ctx, "refreshing the grant", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		usedCount, err := q.UseOAuthRefreshToken(ctx, &usedAt, tokenHash)
		if err != nil {
			return fmt.Errorf("marking the refresh token used: %w", err)
		}
		if usedCount == 0 {
			return auth.ErrTokenUsed
		}
		return insertOAuthTokens(ctx, q, grantID, tokens)
	})
}

// EndOAuthGrant ends grant id of principalID, as them, its tokens with it.
func (s *AuthStore) EndOAuthGrant(ctx context.Context, principalID, id uuid.UUID) error {
	return s.transact(ctx, "ending the grant", principalID, func(ctx context.Context, q *queries.Queries) error {
		deletedCount, err := q.DeleteOAuthGrant(ctx, id, principalID)
		if err != nil {
			return fmt.Errorf("deleting the grant: %w", err)
		}
		if deletedCount == 0 {
			return auth.ErrNotFound
		}
		return event(ctx, q, principalID, "oauth.ended", id, nil)
	})
}

// DeleteExpiredOAuth deletes the requests, codes and tokens that expired before now, and the grants they leave with no
// token, and counts them.
func (s *AuthStore) DeleteExpiredOAuth(ctx context.Context, now time.Time) (int64, error) {
	var total int64
	err := s.db.Everywhere(maintenance).Transact(ctx, "deleting expired OAuth rows", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		authorizationCount, err := q.DeleteExpiredOAuthAuthorizations(ctx, now)
		if err != nil {
			return fmt.Errorf("deleting expired authorizations: %w", err)
		}
		tokenCount, err := q.DeleteExpiredOAuthTokens(ctx, now)
		if err != nil {
			return fmt.Errorf("deleting expired tokens: %w", err)
		}
		grantCount, err := q.DeleteOAuthGrantsWithoutTokens(ctx)
		if err != nil {
			return fmt.Errorf("deleting grants with no token: %w", err)
		}
		total = authorizationCount + tokenCount + grantCount
		return nil
	})
	return total, err
}

// ConnectedApps lists the apps that act in the organization as its members, newest first, each with its member: a
// grant that names organizations names this one alone, as the organization sees nothing of the member's others.
func (s *OrgStore) ConnectedApps(ctx context.Context, orgID uuid.UUID) ([]orgs.ConnectedApp, error) {
	rows, err := s.db.In(orgID).OrganizationOAuthGrants(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the connected apps of organization %s: %w", orgID, err)
	}
	apps := make([]orgs.ConnectedApp, 0, len(rows))
	for _, r := range rows {
		grant := oauthGrant(r.OauthGrant)
		if grant.OrgIDs != nil {
			grant.OrgIDs = []uuid.UUID{orgID}
		}
		apps = append(apps, orgs.ConnectedApp{Grant: grant, Person: auth.Principal{ID: grant.PrincipalID, DisplayName: r.DisplayName, Kind: auth.Kind(r.Kind), Username: orEmpty(r.Username)}})
	}
	return apps, nil
}
