package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"

	"github.com/google/uuid"
)

// AuthorizeRequest is an app's authorization request, as OAuth's authorization endpoint receives it.
type AuthorizeRequest struct {
	ResponseType        string
	ClientID            string
	RedirectURI         string
	State               string
	CodeChallenge       string
	CodeChallengeMethod string
	Resource            string
}

// maxOAuthOrganizations is the most organizations a person may pick for one app.
const maxOAuthOrganizations = 100

// Authorize checks an app's authorization request and records it, to put to its person on the consent page, whose
// address carries the token it returns. A request Cobranch can't answer the app about safely is a *ClientError, which
// the person is told; any other it refuses is an *OAuthError that goes back to the app. An app signs in with
// the authorization code and PKCE (S256) alone, from the client document at its ID.
func (s *Service) Authorize(ctx context.Context, in AuthorizeRequest) (string, error) {
	if s.oauth == nil {
		return "", errors.New("this service authorizes no apps")
	}
	client, redirects, err := s.client(ctx, in.ClientID)
	if err != nil {
		return "", err
	}
	redirectURI, ok := redirectFor(in.RedirectURI, redirects)
	if !ok {
		return "", &ClientError{ClientID: in.ClientID, Reason: ClientReasonRedirect,
			Err: fmt.Errorf("its document doesn't list redirect %q", in.RedirectURI)}
	}
	refuse := func(code, description string) error {
		return &OAuthError{Code: code, Description: description, RedirectURI: redirectURI, State: in.State}
	}
	switch {
	case in.ResponseType != "code":
		return "", refuse("unsupported_response_type", "Cobranch answers response_type code alone")
	case in.CodeChallengeMethod != "S256":
		return "", refuse("invalid_request", "an app signs in with PKCE: code_challenge_method S256")
	case len(in.CodeChallenge) != 43:
		return "", refuse("invalid_request", "code_challenge is a SHA-256 in base64url")
	}
	resource, ok := s.resourceFor(in.Resource)
	if !ok {
		return "", refuse("invalid_target", "Cobranch gives no tokens for that resource")
	}
	token := randomText()
	request := OAuthRequest{Client: client, RedirectURI: redirectURI, State: in.State, CodeChallenge: in.CodeChallenge,
		Resource: resource, ExpiresAt: s.now().Add(oauthRequestLifetime)}
	if err := s.store.CreateOAuthRequest(ctx, Hash(token), request); err != nil {
		return "", fmt.Errorf("recording the authorization request: %w", err)
	}
	return token, nil
}

// resourceFor is the resource a token is asked for: asked, when the service gives tokens for it, or its only one when
// the app asked none (an app that predates resource indicators).
func (s *Service) resourceFor(asked string) (string, bool) {
	resources := s.oauth.settings.Resources
	switch {
	case asked != "":
		return asked, slices.Contains(resources, asked)
	case len(resources) == 1:
		return resources[0], true
	}
	return "", len(resources) == 0
}

// consenter refuses a that is no person signed in with their browser: an app's consent is given on the consent page
// alone, never through a token or a key.
func consenter(a Authentication) error {
	if a.Session.ID == uuid.Nil || a.User.Kind != KindUser {
		return fmt.Errorf("%w: only a person signed in with their browser answers an app", ErrForbidden)
	}
	return nil
}

// OAuthRequest reads the authorization request token names, for the person a signs in to answer on the consent page;
// ErrNotFound once it was answered or expired.
func (s *Service) OAuthRequest(ctx context.Context, a Authentication, token string) (OAuthRequest, error) {
	if err := consenter(a); err != nil {
		return OAuthRequest{}, err
	}
	request, err := s.store.OAuthRequest(ctx, Hash(token))
	if err != nil {
		return OAuthRequest{}, fmt.Errorf("reading the authorization request: %w", err)
	}
	if !s.now().Before(request.ExpiresAt) {
		return OAuthRequest{}, ErrNotFound
	}
	return request, nil
}

// OAuthAnswer is a person's answer on the consent page: allow or deny, and if allow, what the app may do and where,
// OrgIDs nil for every organization of theirs.
type OAuthAnswer struct {
	Allow  bool
	Access OAuthAccess
	OrgIDs []uuid.UUID
}

// AnswerOAuth records the answer of the person a signs in to the authorization request token names, and returns where
// their browser goes next: back to the app, with a code to trade for tokens when they allowed it, or with
// access_denied.
func (s *Service) AnswerOAuth(ctx context.Context, a Authentication, token string, answer OAuthAnswer) (string, error) {
	if s.oauth == nil {
		return "", errors.New("this service authorizes no apps")
	}
	request, err := s.OAuthRequest(ctx, a, token)
	if err != nil {
		return "", err
	}
	issuer := s.oauth.settings.Issuer
	if !answer.Allow {
		if err := s.store.DenyOAuthRequest(ctx, Hash(token)); err != nil {
			return "", fmt.Errorf("recording the refusal: %w", err)
		}
		refusal := &OAuthError{Code: "access_denied", Description: "the person refused the app", RedirectURI: request.RedirectURI, State: request.State}
		return refusal.Redirect(issuer), nil
	}
	approval, err := s.approvalOf(ctx, a.User.ID, answer)
	if err != nil {
		return "", err
	}
	code := randomText()
	if err := s.store.AllowOAuthRequest(ctx, Hash(token), approval, Hash(code), s.now().Add(oauthCodeLifetime)); err != nil {
		return "", fmt.Errorf("recording the approval: %w", err)
	}
	return withQuery(request.RedirectURI, url.Values{"code": {code}, "state": {request.State}, "iss": {issuer}}), nil
}

// approvalOf is principalID's yes of answer, or why it isn't one: an access of OAuthRead or OAuthWrite, or of
// OAuthAdminister from a person who manages the installation, and either every organization or, but for
// OAuthAdminister, 1 to maxOAuthOrganizations picked ones.
func (s *Service) approvalOf(ctx context.Context, principalID uuid.UUID, answer OAuthAnswer) (OAuthApproval, error) {
	switch answer.Access {
	case OAuthRead, OAuthWrite:
	case OAuthAdminister:
		if err := s.administers(ctx, principalID, answer); err != nil {
			return OAuthApproval{}, err
		}
	default:
		return OAuthApproval{}, &ValidationError{Field: "access", Code: "oauth.access_invalid",
			Message: "an app may read, read and write, or, an administrator's, run the installation too"}
	}
	orgIDs := answer.OrgIDs
	if orgIDs != nil {
		orgIDs = slices.Compact(slices.SortedFunc(slices.Values(orgIDs), func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) }))
		if len(orgIDs) == 0 || len(orgIDs) > maxOAuthOrganizations || slices.Contains(orgIDs, uuid.Nil) {
			return OAuthApproval{}, &ValidationError{Field: "organizations", Code: "oauth.organizations_invalid",
				Message: fmt.Sprintf("pick 1 to %d organizations, or every one", maxOAuthOrganizations)}
		}
	}
	return OAuthApproval{PrincipalID: principalID, Access: answer.Access, OrgIDs: orgIDs}, nil
}

// administers is nil when principalID may let an app run the installation, as answer asks: they manage it, and let the
// app act in every organization, since running the installation reaches them all.
func (s *Service) administers(ctx context.Context, principalID uuid.UUID, answer OAuthAnswer) error {
	err := s.oauth.authorizer.Can(ctx, principalID, "installation.manage", ScopeInstallation, uuid.Nil)
	if errors.Is(err, ErrForbidden) {
		return &ValidationError{Field: "access", Code: "oauth.access_invalid",
			Message: "only an administrator may let an app run the installation"}
	}
	if err != nil {
		return fmt.Errorf("checking %s manages the installation: %w", principalID, err)
	}
	if answer.OrgIDs != nil {
		return &ValidationError{Field: "organizations", Code: "oauth.organizations_invalid",
			Message: "an app that runs the installation acts in every organization"}
	}
	return nil
}
