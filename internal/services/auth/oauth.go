package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Lifetimes of OAuth's requests, codes and tokens
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Signing in with OAuth").
const (
	// OAuthAccessLifetime is how long an app's access token acts.
	OAuthAccessLifetime = time.Hour
	// OAuthRefreshLifetime is how long an app's refresh token lasts unused: an app that refreshes within it keeps its
	// access until its person ends it.
	OAuthRefreshLifetime = 30 * 24 * time.Hour
	// oauthRequestLifetime is how long an app's request waits for its person's answer on the consent page.
	oauthRequestLifetime = 10 * time.Minute
	// oauthCodeLifetime is how long the code a person's yes gives the app may be traded for tokens.
	oauthCodeLifetime = time.Minute
)

// OAuthAccess is what a person let an app do as them: read, read and write, or, an administrator, run the installation too.
type OAuthAccess string

// The accesses a person picks from on the consent page.
const (
	// OAuthRead lets the app use only the person's OAuthReadPermissions.
	OAuthRead OAuthAccess = "read"
	// OAuthWrite lets the app do what the person may, but manage the installation.
	OAuthWrite OAuthAccess = "write"
	// OAuthAdminister lets the app do what the person may, managing the installation included: offered only to a
	// person who manages it, and always in every organization, since running the installation reaches them all.
	OAuthAdminister OAuthAccess = "administer"
)

// OAuthReadPermissions are what an app that may only read uses of its person's permissions: those that read and change
// nothing.
var OAuthReadPermissions = []string{"artifacts.list", "artifacts.read", "issues.read", "org.audit.read", "org.read", "org.view", "repo.read"}

// oauthWithholds are what an app may use only when its person let it run the installation: managing the installation.
var oauthWithholds = []string{"installation.manage", "installation.users.manage"}

// OAuthClient is an app that signs in with OAuth: the URL of the client document it publishes, which is its ID, and
// the name that document gives it.
type OAuthClient struct {
	ID   string
	Name string
}

// OAuthGrant is what a person let an app do as them: read, read and write, or run the installation too, in every
// organization of theirs, those they join later included, or, but for running the installation, only in OrgIDs. It
// lasts until the person ends it, the app revokes it, a refresh token of it is used twice, or its last token expires.
type OAuthGrant struct {
	ID          uuid.UUID
	PrincipalID uuid.UUID
	Client      OAuthClient
	RedirectURI string
	Access      OAuthAccess
	// OrgIDs are the organizations the app acts in; nil for every one of its person's.
	OrgIDs []uuid.UUID
	// Resource is the server the app's tokens were asked for: the MCP server's URL.
	Resource   string
	CreatedAt  time.Time
	LastUsedAt time.Time
}

// Reaches reports whether the grant lets its app act in organization orgID.
func (g OAuthGrant) Reaches(orgID uuid.UUID) bool {
	return g.OrgIDs == nil || slices.Contains(g.OrgIDs, orgID)
}

// OAuthRequest is an authorization an app asked for, which waits for its person's answer on the consent page.
type OAuthRequest struct {
	Client        OAuthClient
	RedirectURI   string
	State         string
	CodeChallenge string
	Resource      string
	ExpiresAt     time.Time
}

// OAuthApproval is a person's yes to an app: who, and what they let it do.
type OAuthApproval struct {
	PrincipalID uuid.UUID
	Access      OAuthAccess
	OrgIDs      []uuid.UUID
}

// OAuthCode is the authorization a code was given for: the request and the person's yes, and the grant that trading the
// code made, uuid.Nil until it is traded.
type OAuthCode struct {
	Request   OAuthRequest
	Approval  OAuthApproval
	GrantID   uuid.UUID
	ExpiresAt time.Time
}

// OAuthTokenKind is what an app's token is: an access token, which acts, or a refresh token, which gets new ones.
type OAuthTokenKind string

// The token kinds.
const (
	OAuthAccessToken  OAuthTokenKind = "access"
	OAuthRefreshToken OAuthTokenKind = "refresh"
)

// OAuthToken is an app's token, with the grant it acts for. UsedAt is when a refresh token was used, zero until then.
type OAuthToken struct {
	Kind      OAuthTokenKind
	ExpiresAt time.Time
	UsedAt    time.Time
	Grant     OAuthGrant
}

// IssuedOAuthToken is a token being given to an app, as the database keeps it: its secret's hash.
type IssuedOAuthToken struct {
	Hash      []byte
	Kind      OAuthTokenKind
	ExpiresAt time.Time
}

// ClientDocuments fetches the client document an app publishes at its ID, a public https URL.
type ClientDocuments interface {
	Fetch(ctx context.Context, clientID string) ([]byte, error)
}

// OAuthSettings is the Auth server's OAuth configuration: its public URL, which is its issuer, and the servers an app
// may ask tokens for, the MCP server's URL.
type OAuthSettings struct {
	Issuer    string
	Resources []string
}

// oauth is what the service needs to authorize apps (OfferOAuth).
type oauth struct {
	documents ClientDocuments
	// authorizer tells who manages the installation, the only people who may let an app run it.
	authorizer *Authorizer
	settings   OAuthSettings
}

// OfferOAuth lets the service authorize apps that sign in with OAuth: it reads their client documents through
// documents, and asks authorizer whether a person who lets an app run the installation manages it. Only the Auth
// server offers it; any service resolves an app's access token.
func (s *Service) OfferOAuth(documents ClientDocuments, authorizer *Authorizer, settings OAuthSettings) {
	s.oauth = &oauth{documents: documents, authorizer: authorizer, settings: settings}
}

// OAuthSettings returns the service's OAuth settings, and whether it offers OAuth.
func (s *Service) OAuthSettings() (OAuthSettings, bool) {
	if s.oauth == nil {
		return OAuthSettings{}, false
	}
	return s.oauth.settings, true
}

// The errors of OAuth the domain answers.
var (
	// ErrCodeTraded is a code traded for tokens already.
	ErrCodeTraded = errors.New("the code was traded already")
	// ErrTokenUsed is a refresh token used already.
	ErrTokenUsed = errors.New("the refresh token was used already")
)

// OAuthError is an authorization or a token request that OAuth refuses: Code is OAuth's error code
// (invalid_request, invalid_grant, unsupported_grant_type, invalid_target, access_denied...). An authorization's goes
// back to its app at RedirectURI, with State; a token request's has no RedirectURI.
type OAuthError struct {
	Code        string
	Description string
	RedirectURI string
	State       string
}

func (e *OAuthError) Error() string {
	return e.Code + ": " + e.Description
}

// Redirect is the address that tells the app of the error, with the issuer it came from: an authorization's only.
func (e *OAuthError) Redirect(issuer string) string {
	return withQuery(e.RedirectURI, url.Values{"error": {e.Code}, "error_description": {e.Description}, "state": {e.State}, "iss": {issuer}})
}

// ClientError is an authorization Cobranch can't put to its person, since it can't tell who would get their answer:
// the app's ID is no client document's URL, its document can't be read or isn't valid, or it doesn't list where the
// request sends the answer. The person is told, and the app nothing. Reason is one of the ClientReason constants.
type ClientError struct {
	ClientID string
	Reason   string
	Err      error
}

// The reasons of a ClientError.
const (
	ClientReasonID       = "client_id"
	ClientReasonDocument = "client_document"
	ClientReasonRedirect = "redirect_uri"
)

func (e *ClientError) Error() string {
	return fmt.Sprintf("app %q: %s: %v", e.ClientID, e.Reason, e.Err)
}

func (e *ClientError) Unwrap() error {
	return e.Err
}

// refuseApps refuses a request that comes with an app's token: an app never manages its person's sessions, tokens, keys
// or apps, which takes the person, signed in themselves.
func refuseApps(ctx context.Context) error {
	if v, ok := Viewer(ctx); ok && v.Credential.Kind == CredentialOAuth {
		return fmt.Errorf("%w: an app never manages its person's sessions, tokens, keys or apps", ErrForbidden)
	}
	return nil
}

// ErrReadOnlyApp is a change asked with the token of an app its person let only read.
var ErrReadOnlyApp = fmt.Errorf("%w: the app's person let it only read", ErrForbidden)

// RefuseReadOnlyApps is ErrReadOnlyApp under the token of an app its person let only read, and nil under any other
// credential. Such an app keeps only its person's OAuthReadPermissions (oauthNarrowed), but a person also changes what
// is theirs without a permission (their preferences, memberships, invitations and own conversations), so the APIs ask
// it before every change, whatever it changes.
func RefuseReadOnlyApps(ctx context.Context) error {
	if v, ok := Viewer(ctx); ok && v.Credential.Kind == CredentialOAuth && v.Credential.OAuth.Access == OAuthRead {
		return ErrReadOnlyApp
	}
	return nil
}

// withQuery is address with values added to its query; values that are empty are left out.
func withQuery(address string, values url.Values) string {
	u, err := url.Parse(address)
	if err != nil {
		return address
	}
	q := u.Query()
	for k, vs := range values {
		for _, v := range vs {
			if v != "" {
				q.Add(k, v)
			}
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}
