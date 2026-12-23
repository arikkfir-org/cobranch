package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// TokenRequest is an app's request at OAuth's token endpoint: trading a code (authorization_code) or a refresh token
// (refresh_token) for new tokens. An app proves nothing but its ID, with the PKCE verifier for a code.
type TokenRequest struct {
	GrantType    string
	ClientID     string
	Code         string
	CodeVerifier string
	RedirectURI  string
	RefreshToken string
	Resource     string
}

// TokenSet is what the token endpoint gives an app: an access token that acts for ExpiresIn, and a refresh token that
// gets the next ones.
type TokenSet struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    time.Duration
}

// Exchange gives an app tokens for a code its person's yes gave it, or for its refresh token, which it replaces: each
// is good once, and one used twice ends its grant, since someone else holds it too. It refuses with an *OAuthError.
func (s *Service) Exchange(ctx context.Context, in TokenRequest) (TokenSet, error) {
	switch in.GrantType {
	case "authorization_code":
		return s.trade(ctx, in)
	case "refresh_token":
		return s.refresh(ctx, in)
	}
	return TokenSet{}, &OAuthError{Code: "unsupported_grant_type", Description: "Cobranch trades an authorization_code or a refresh_token"}
}

// invalidGrant refuses a token request whose code or refresh token gives the app nothing.
func invalidGrant(description string) error {
	return &OAuthError{Code: "invalid_grant", Description: description}
}

// trade gives an app the grant and tokens for a code: the app that asked for it, with the verifier of its challenge,
// within the code's minute.
func (s *Service) trade(ctx context.Context, in TokenRequest) (TokenSet, error) {
	if in.Code == "" || in.CodeVerifier == "" {
		return TokenSet{}, &OAuthError{Code: "invalid_request", Description: "trading a code takes the code and its code_verifier"}
	}
	codeHash := Hash(in.Code)
	code, err := s.store.OAuthCode(ctx, codeHash)
	if errors.Is(err, ErrNotFound) {
		return TokenSet{}, invalidGrant("the code is unknown or expired")
	}
	if err != nil {
		return TokenSet{}, fmt.Errorf("reading the code: %w", err)
	}
	if code.GrantID != uuid.Nil {
		return TokenSet{}, s.reused(ctx, code.Approval.PrincipalID, code.GrantID, "the code was traded already")
	}
	request := code.Request
	switch {
	case !s.now().Before(code.ExpiresAt):
		return TokenSet{}, invalidGrant("the code is unknown or expired")
	case in.ClientID != request.Client.ID:
		return TokenSet{}, invalidGrant("the code was given to another app")
	case in.RedirectURI != "" && in.RedirectURI != request.RedirectURI:
		return TokenSet{}, invalidGrant("the code was sent to another redirect_uri")
	case PKCEChallenge(in.CodeVerifier) != request.CodeChallenge:
		return TokenSet{}, invalidGrant("the code_verifier doesn't match the code's challenge")
	case in.Resource != "" && in.Resource != request.Resource:
		return TokenSet{}, &OAuthError{Code: "invalid_target", Description: "the code was given for another resource"}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return TokenSet{}, fmt.Errorf("making the grant's ID: %w", err)
	}
	grant := OAuthGrant{ID: id, PrincipalID: code.Approval.PrincipalID, Client: request.Client, RedirectURI: request.RedirectURI,
		Access: code.Approval.Access, OrgIDs: code.Approval.OrgIDs, Resource: request.Resource, CreatedAt: s.now()}
	set, issued := s.issue()
	err = s.store.TradeOAuthCode(ctx, codeHash, grant, issued)
	if errors.Is(err, ErrCodeTraded) {
		return TokenSet{}, s.retraded(ctx, codeHash)
	}
	if err != nil {
		return TokenSet{}, fmt.Errorf("granting the app: %w", err)
	}
	return set, nil
}

// retraded ends the grant whose code was just traded again, by another request at the same moment.
func (s *Service) retraded(ctx context.Context, codeHash []byte) error {
	code, err := s.store.OAuthCode(ctx, codeHash)
	if err != nil {
		return fmt.Errorf("reading the code traded twice: %w", err)
	}
	return s.reused(ctx, code.Approval.PrincipalID, code.GrantID, "the code was traded already")
}

// reused ends grant grantID of principalID, whose code or refresh token came twice, and refuses the request: one of the
// two holders is not the app.
func (s *Service) reused(ctx context.Context, principalID, grantID uuid.UUID, description string) error {
	if err := s.store.EndOAuthGrant(ctx, principalID, grantID); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("ending the grant whose secret came twice: %w", err)
	}
	return invalidGrant(description)
}

// refresh gives an app new tokens for its refresh token, which they replace.
func (s *Service) refresh(ctx context.Context, in TokenRequest) (TokenSet, error) {
	if !ValidSecret(PrefixOAuthRefresh, in.RefreshToken) {
		return TokenSet{}, invalidGrant("the refresh token is unknown or expired")
	}
	tokenHash := Hash(in.RefreshToken)
	token, user, err := s.store.OAuthToken(ctx, tokenHash)
	if errors.Is(err, ErrNotFound) {
		return TokenSet{}, invalidGrant("the refresh token is unknown or expired")
	}
	if err != nil {
		return TokenSet{}, fmt.Errorf("reading the refresh token: %w", err)
	}
	grant := token.Grant
	switch {
	case token.Kind != OAuthRefreshToken || !s.now().Before(token.ExpiresAt) || user.Suspended:
		return TokenSet{}, invalidGrant("the refresh token is unknown or expired")
	case in.ClientID != grant.Client.ID:
		return TokenSet{}, invalidGrant("the refresh token was given to another app")
	case !token.UsedAt.IsZero():
		return TokenSet{}, s.reused(ctx, grant.PrincipalID, grant.ID, "the refresh token was used already")
	case in.Resource != "" && in.Resource != grant.Resource:
		return TokenSet{}, &OAuthError{Code: "invalid_target", Description: "the grant is for another resource"}
	}
	set, issued := s.issue()
	err = s.store.RefreshOAuthGrant(ctx, tokenHash, grant.ID, s.now(), issued)
	if errors.Is(err, ErrTokenUsed) {
		return TokenSet{}, s.reused(ctx, grant.PrincipalID, grant.ID, "the refresh token was used already")
	}
	if err != nil {
		return TokenSet{}, fmt.Errorf("refreshing the grant: %w", err)
	}
	return set, nil
}

// issue makes an access token and a refresh token, and their rows.
func (s *Service) issue() (TokenSet, []IssuedOAuthToken) {
	now := s.now()
	set := TokenSet{AccessToken: NewSecret(PrefixOAuthAccess), RefreshToken: NewSecret(PrefixOAuthRefresh), ExpiresIn: OAuthAccessLifetime}
	return set, []IssuedOAuthToken{
		{Hash: Hash(set.AccessToken), Kind: OAuthAccessToken, ExpiresAt: now.Add(OAuthAccessLifetime)},
		{Hash: Hash(set.RefreshToken), Kind: OAuthRefreshToken, ExpiresAt: now.Add(OAuthRefreshLifetime)},
	}
}

// RevokeOAuth ends the grant of an app's token, access or refresh, when app clientID holds it: the app signs out. A
// token that is unknown, or another app's, changes nothing and is no error (RFC 7009).
func (s *Service) RevokeOAuth(ctx context.Context, token, clientID string) error {
	if !ValidSecret(PrefixOAuthAccess, token) && !ValidSecret(PrefixOAuthRefresh, token) {
		return nil
	}
	found, _, err := s.store.OAuthToken(ctx, Hash(token))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the token: %w", err)
	}
	if found.Grant.Client.ID != clientID {
		return nil
	}
	if err := s.store.EndOAuthGrant(ctx, found.Grant.PrincipalID, found.Grant.ID); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("ending the grant: %w", err)
	}
	return nil
}

// authenticateOAuth resolves an app's access token to the person it acts as, held to its grant
// (Credential.OAuth), which the Authorizer applies.
func (s *Service) authenticateOAuth(ctx context.Context, tokenHash []byte) (Authentication, error) {
	token, user, err := s.store.OAuthToken(ctx, tokenHash)
	if errors.Is(err, ErrNotFound) {
		return Authentication{}, ErrUnauthenticated
	}
	if err != nil {
		return Authentication{}, fmt.Errorf("finding the app's token: %w", err)
	}
	if token.Kind != OAuthAccessToken || !s.now().Before(token.ExpiresAt) {
		return Authentication{}, ErrUnauthenticated
	}
	return s.actingApp(ctx, token.Grant, user, token.ExpiresAt)
}

// authenticateOAuthGrant resolves an app's grant grantID to the person it acts as, held to it, while it lasts: what a
// Git credential an app made acts through, whichever of the grant's access tokens the app made it with.
func (s *Service) authenticateOAuthGrant(ctx context.Context, grantID uuid.UUID) (Authentication, error) {
	grant, user, err := s.store.OAuthGrant(ctx, grantID)
	if errors.Is(err, ErrNotFound) {
		return Authentication{}, ErrUnauthenticated
	}
	if err != nil {
		return Authentication{}, fmt.Errorf("finding the app's grant: %w", err)
	}
	return s.actingApp(ctx, grant, user, time.Time{})
}

// actingApp is who an app acts as under grant: its person, held to the grant (Credential.OAuth), which the Authorizer
// applies, until expiresAt, zero for no end of its own; ErrUnauthenticated for a person who is suspended. The grant is
// marked used, at most once a minute.
func (s *Service) actingApp(ctx context.Context, grant OAuthGrant, user User, expiresAt time.Time) (Authentication, error) {
	if user.Suspended || user.Kind != KindUser {
		return Authentication{}, ErrUnauthenticated
	}
	now := s.now()
	credential := Credential{ID: grant.ID, Kind: CredentialOAuth, PrincipalID: user.ID, CreatedAt: grant.CreatedAt,
		CreatedBy: user.ID, ExpiresAt: expiresAt, LastUsedAt: grant.LastUsedAt, Name: grant.Client.Name, OAuth: grant}
	if now.Sub(credential.LastUsedAt) >= touchEvery {
		if err := s.store.TouchCredential(ctx, credential.ID, credential.Kind, now); err != nil {
			return Authentication{}, fmt.Errorf("marking the grant used: %w", err)
		}
		credential.LastUsedAt = now
		credential.OAuth.LastUsedAt = now
	}
	return Authentication{User: user, Credential: credential}, nil
}

// ConnectedApps lists the apps user userID let act as them, newest first: their grants, which their account shows.
func (s *Service) ConnectedApps(ctx context.Context, userID uuid.UUID) ([]OAuthGrant, error) {
	grants, err := s.store.OAuthGrants(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("listing the connected apps: %w", err)
	}
	return grants, nil
}

// EndConnectedApp ends user userID's grant id to an app, or ErrNotFound; the app's tokens stop working at once. An
// app's token ends none (ErrForbidden): an app ends its own access by revoking its token (RevokeOAuth).
func (s *Service) EndConnectedApp(ctx context.Context, userID, id uuid.UUID) error {
	if err := refuseApps(ctx); err != nil {
		return err
	}
	if err := s.store.EndOAuthGrant(ctx, userID, id); err != nil {
		return fmt.Errorf("ending the app's access: %w", err)
	}
	return nil
}

// DeleteExpiredOAuth drops the authorization requests, codes and tokens that expired, and the grants they leave with
// no token: the maintenance job's hourly task.
func (s *Service) DeleteExpiredOAuth(ctx context.Context) (int64, error) {
	deletedCount, err := s.store.DeleteExpiredOAuth(ctx, s.now())
	if err != nil {
		return 0, fmt.Errorf("deleting expired OAuth rows: %w", err)
	}
	return deletedCount, nil
}
