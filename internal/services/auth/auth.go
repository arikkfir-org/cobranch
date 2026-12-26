// Package auth is the domain of sign-in: identity providers, users and their identities, sign-in flows, sessions and
// the grants a sign-in makes. It knows nothing of HTTP, OpenID Connect's wire format or PostgreSQL: adapters bring
// those through its ports, Provider and Store (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/sign-in-and-organizations.mdx).
package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Kind is the kind of a principal. This slice makes users; Anonymous is built in; the other kinds come with their
// slices, as rows of the same table.
type Kind string

// The principal kinds.
const (
	KindUser      Kind = "user"
	KindAnonymous Kind = "anonymous"
	// KindAPIKey is an API key: a principal of an organization that a script acts as, with its own grants.
	KindAPIKey Kind = "api_key"
	// KindJob is a job a repository declares: a principal of its organization that the job's runs act as.
	KindJob Kind = "job"
	// KindAgent is an agent: a principal of an organization that does the tasks its members assign it.
	KindAgent Kind = "agent"
	// KindTarget is a delivery target a repository declares: a principal of its organization that its deliveries act
	// as.
	KindTarget Kind = "target"
	// KindMirror is a mirror a repository keeps on another Git host: a principal of its organization that holds
	// Secret reader on the mirror's credential and nothing else.
	KindMirror Kind = "mirror"
	// KindInstallation is the installation itself: Cobranch, one built-in principal (CobranchID).
	KindInstallation Kind = "installation"
)

// AnonymousID is the ID of Anonymous, the built-in principal of whoever is not signed in, which the first migration
// writes.
var AnonymousID = uuid.MustParse("00000000-0000-7000-8000-000000000001")

// CobranchID is the ID of Cobranch, the built-in principal of the installation, which migration 90 writes: who does
// what Cobranch does by itself, such as archiving the branches a repository's policy names. It holds no grant and no
// credential, so nobody acts as it.
var CobranchID = uuid.MustParse("00000000-0000-7000-8000-000000000002")

// The built-in roles, by the IDs migration 2 gives them, and migration 40 RoleOrgAutomation, for agents that read and
// review every repository: those a sign-in grants, the organizations' and the repositories'.
var (
	RoleInstallationAdmin = uuid.MustParse("00000000-0000-7000-8000-000000000101")
	RoleInstallationUser  = uuid.MustParse("00000000-0000-7000-8000-000000000102")
	RoleOwner             = uuid.MustParse("00000000-0000-7000-8000-000000000201")
	RoleMember            = uuid.MustParse("00000000-0000-7000-8000-000000000202")
	RoleGuest             = uuid.MustParse("00000000-0000-7000-8000-000000000203")
	RoleOrgAutomation     = uuid.MustParse("00000000-0000-7000-8000-000000000204")
	RoleReader            = uuid.MustParse("00000000-0000-7000-8000-000000000301")
	RoleDeveloper         = uuid.MustParse("00000000-0000-7000-8000-000000000302")
	RoleMaintainer        = uuid.MustParse("00000000-0000-7000-8000-000000000303")
	RoleAutomation        = uuid.MustParse("00000000-0000-7000-8000-000000000304")
	// RoleSecretReader holds secrets.read alone: migration 30 adds it, the one role a secret grants.
	RoleSecretReader = uuid.MustParse("00000000-0000-7000-8000-000000000305")
	// RoleArtifactViewer, RoleArtifactEditor and RoleArtifactOwner hold the artifact permissions, from viewing to
	// managing: migration 49 adds them, the roles an artifact grants.
	RoleArtifactViewer = uuid.MustParse("00000000-0000-7000-8000-000000000306")
	RoleArtifactEditor = uuid.MustParse("00000000-0000-7000-8000-000000000307")
	RoleArtifactOwner  = uuid.MustParse("00000000-0000-7000-8000-000000000308")
	// RoleArtifactLister holds artifacts.list alone: migration 55 adds it, the role that lists artifacts without
	// opening them, granted on a repository or on a person.
	RoleArtifactLister = uuid.MustParse("00000000-0000-7000-8000-000000000309")
	// RoleIssueReader and RoleIssueEditor hold issues.read, and issues.write too: migration 185 adds them, the roles an
	// issue grants, and nothing else.
	RoleIssueReader = uuid.MustParse("00000000-0000-7000-8000-000000000401")
	RoleIssueEditor = uuid.MustParse("00000000-0000-7000-8000-000000000402")
	// RoleVisitor holds org.view alone and RolePublicReader repo.read and issues.read: migration 94 adds them, the
	// roles Anonymous holds, and no other principal, at a public organization and on a public repository.
	RoleVisitor      = uuid.MustParse("00000000-0000-7000-8000-000000000205")
	RolePublicReader = uuid.MustParse("00000000-0000-7000-8000-000000000310")
)

// AnonymousRoles are the roles Anonymous holds, and the only ones: nobody else is granted them, and no list of the
// roles a person grants names them.
var AnonymousRoles = []uuid.UUID{RoleVisitor, RolePublicReader}

// Source says what made a grant, so that a declarative source takes back only what it gave.
type Source string

// The grant sources.
const (
	// SourceGrant is a grant somebody made.
	SourceGrant Source = "grant"
	// SourceAdmins is Installation admin, granted at sign-in to an email the installation's values list.
	SourceAdmins Source = "admins"
	// SourceSelfServe is Installation user, granted at sign-up while self-serve organizations are on.
	SourceSelfServe Source = "self_serve"
	// SourceEntry is Owner, granted to an installation's administrator who entered the organization from the
	// Back-office.
	SourceEntry Source = "entry"
)

// SeedIssuer is the issuer of the identities the demo data makes: no provider has it, and the Auth server signs in as
// one of them only while seeding is on.
const SeedIssuer = "cobranch:seed"

// Principal is an actor: whoever a credential resolves to, or Anonymous without one.
type Principal struct {
	ID          uuid.UUID
	Kind        Kind
	DisplayName string
	// Username names a person or an agent installation-wide; empty for every other kind, a person who never signed
	// in, and a repository's agent whose name another holds.
	Username  string
	Suspended bool
}

// Anonymous is the principal of a request with no credential.
var Anonymous = Principal{ID: AnonymousID, Kind: KindAnonymous, DisplayName: "Anonymous"}

// User is a person's principal, with the emails they hold.
type User struct {
	Principal
	Emails    []Email
	CreatedAt time.Time
	// Version counts the principal's changes, such as a new username, from 1.
	Version int64
}

// Email is an email a user holds, verified or not. A user holds one from sign-up, and more in a later slice.
type Email struct {
	Email    string
	Verified bool
}

// SeedUser is a demo user the sign-in page offers while seeding is on: the subject of their SeedIssuer identity signs
// them in.
type SeedUser struct {
	Subject     string
	DisplayName string
	Email       string
}

// Identity is a user at an identity provider: the provider's issuer and the subject it gave, never the email.
type Identity struct {
	Issuer        string
	Subject       string
	UserID        uuid.UUID
	Email         string
	EmailVerified bool
	Name          string
	LastSignInAt  time.Time
}

// Claims is what an identity provider says about the person who just signed in there.
type Claims struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	// Name is the person's display name, or "" when the provider gave none.
	Name string
}

// Flow is a sign-in that began and waits for the provider's answer: a row, bound to its browser by a cookie.
type Flow struct {
	// StateHash is the hash of the state the provider echoes back, and the row's key.
	StateHash []byte
	// BrowserHash is the hash of the token the flow cookie carries.
	BrowserHash  []byte
	ProviderID   string
	Nonce        string
	PKCEVerifier string
	ReturnPath   string
	ExpiresAt    time.Time
}

// Session is a signed-in browser: a row whose token the cookie carries, hashed.
type Session struct {
	ID        uuid.UUID
	TokenHash []byte
	UserID    uuid.UUID
	// Issuer and Subject name the identity that signed in; empty for a seeded sign-in.
	Issuer, Subject string
	CreatedAt       time.Time
	LastSeenAt      time.Time
	IdleExpiresAt   time.Time
	ExpiresAt       time.Time
	RevokedAt       time.Time
	UserAgent       string
	IP              string
}

// Live reports whether the session signs its user in at now: not revoked, used lately and not aged out.
func (s Session) Live(now time.Time) bool {
	return s.RevokedAt.IsZero() && now.Before(s.IdleExpiresAt) && now.Before(s.ExpiresAt)
}

// CredentialKind is what a credential is: an API key's secret, a user's personal token or SSH key, a run's token, a
// task token, or a delivery's token.
type CredentialKind string

// The credential kinds.
const (
	// CredentialAPIKey is an API key's secret, which acts as the key and holds what the key's grants give.
	CredentialAPIKey CredentialKind = "api_key"
	// CredentialPersonalToken is a personal token, which acts as the user who made it, narrowed to its permissions.
	CredentialPersonalToken CredentialKind = "personal_token"
	// CredentialSSHKey is an SSH public key, which acts as the user who added it, unnarrowed, as their session would.
	CredentialSSHKey CredentialKind = "ssh_key"
	// CredentialRunToken is a run's token, which acts as the run's job while it runs: it reads the run's organization
	// and does what the job declared on the run's repository, besides what the job's grants give.
	CredentialRunToken CredentialKind = "run_token"
	// CredentialTaskToken is a task token, which acts as an agent for one of its tasks, capped by the task's assigner.
	CredentialTaskToken CredentialKind = "task_token"
	// CredentialDeliveryToken is a delivery's token, which acts as the delivery's target while it renders: it reads the
	// delivery's organization and repository, to check its commit out, and uploads its render, which no other
	// credential may.
	CredentialDeliveryToken CredentialKind = "delivery_token"
	// CredentialOAuth is an app's access token, which acts as the person who let the app in, held to what they let it
	// do (OAuthGrant).
	CredentialOAuth CredentialKind = "oauth"
)

// Credential is a secret that acts as a principal: an API key's or a user's personal token, shown once when made and
// kept hashed. The Authorization header carries it as a bearer token, and a Git client as a password. A user's SSH key
// is one too, whose secret is the private key its user keeps: a Git client proves it over SSH.
type Credential struct {
	ID          uuid.UUID
	Kind        CredentialKind
	PrincipalID uuid.UUID
	// Hint is the secret's last four characters, which the Console shows; an SSH key's SHA256 fingerprint.
	Hint      string
	CreatedAt time.Time
	CreatedBy uuid.UUID
	// ExpiresAt is when the credential stops working; zero for one that never expires, which no personal token is and
	// every SSH key is.
	ExpiresAt  time.Time
	LastUsedAt time.Time
	RevokedAt  time.Time
	// Name is what a personal token's or an SSH key's user called it; an API key's secret has none.
	Name string
	// Permissions are the permissions a personal token may use, sorted; nil for an API key's secret.
	Permissions []string
	// Version counts the changes of a personal token's permissions, from 1, and is its ETag; its use changes nothing of
	// it. 0 for a token that isn't among the credentials, such as a run's.
	Version int64
	// Issuer and Subject name the identity of the session that made a personal token; empty for an API key's secret.
	Issuer, Subject string
	// PublicKey is an SSH key's public half, its type and base64, as an authorized_keys line has it without a comment;
	// empty for the others.
	PublicKey string
	// OrgID and RepoID are where a run's or a delivery's token acts: its organization and repository; uuid.Nil for the
	// others. Its ID is its run's or its delivery's, and its Permissions what its job declared, or a delivery's
	// repo.read.
	OrgID, RepoID uuid.UUID
	// Task is the task a task token works; zero for the others.
	Task TaskGrant
	// OAuth is what an app's access token may do, as its grant says; zero for the others. Its ID is the grant's and
	// its Name the app's.
	OAuth OAuthGrant
}

// TaskGrant is what a task token acts for: its task, the task's organization, and its assigner, whose permissions cap
// the agent's. AssignerID is the agent's own for a task Cobranch started, and uuid.Nil once the assigner is gone, when
// the token may do nothing.
type TaskGrant struct {
	ID, OrgID, AssignerID uuid.UUID
	// Private is whether the task was asked in its assigner's private conversation, which its token then reaches, in
	// ThreadID alone, the thread it talks in; uuid.Nil for a task that talks in none yet.
	Private  bool
	ThreadID uuid.UUID
	// IsJob is whether the task is a job's run's, which may do nothing once its run ended.
	IsJob bool
	// IsReview is whether the task is a review, which reads and says what it thinks, and changes nothing else.
	IsReview bool
	// AtCommit is whether the task works at one commit, such as an archived branch's head, which it reads and pushes
	// nothing from.
	AtCommit bool
	// Run is what the job's run the task is may do while it runs, which caps the task in place of the job's own grants;
	// zero for a task of no run, and once the run ended.
	Run RunGrant
}

// RunGrant is what a job's run may do: its repository, and what its job declared there.
type RunGrant struct {
	RepoID      uuid.UUID
	Permissions []string
}

// Live reports whether the credential acts at now: not revoked and not expired.
func (c Credential) Live(now time.Time) bool {
	return c.RevokedAt.IsZero() && (c.ExpiresAt.IsZero() || now.Before(c.ExpiresAt))
}

// Client is what a session records about the browser that made it.
type Client struct {
	UserAgent string
	IP        string
}

// Grant is a role given to a principal at a scope; this slice grants at the installation alone.
type Grant struct {
	RoleID uuid.UUID
	Source Source
}

// SignUp is a new user: the identity that signed up, its verified email if any, and the installation grants it gets.
type SignUp struct {
	Principal Principal
	Identity  Identity
	Grants    []Grant
	// Adopt signs the identity up as Principal, a login-less user who holds its verified email unverified, rather than
	// as a new user: the email turns verified, and the commits a push gave them are the identity's at once.
	Adopt bool
}

// Policy is an installation's sign-up policy.
type Policy string

// The sign-up policies.
const (
	// PolicyAnyone lets any identity sign up.
	PolicyAnyone Policy = "anyone"
	// PolicyDomains lets a verified email in a listed domain sign up.
	PolicyDomains Policy = "domains"
	// PolicyInvited lets only a verified email with a pending invitation sign up.
	PolicyInvited Policy = "invited"
)

// ParsePolicy reads a policy from its name.
func ParsePolicy(s string) (Policy, error) {
	switch p := Policy(s); p {
	case PolicyAnyone, PolicyDomains, PolicyInvited:
		return p, nil
	default:
		return "", fmt.Errorf("%q is not a sign-up policy: anyone, domains or invited", s)
	}
}

// The errors the domain answers; an adapter maps each to its status.
var (
	// ErrNotFound is a row that isn't there.
	ErrNotFound = errors.New("not found")
	// ErrUnknownProvider is a provider the installation doesn't list.
	ErrUnknownProvider = errors.New("unknown identity provider")
	// ErrFlow is a sign-in that can't be finished: late, used, or begun in another browser.
	ErrFlow = errors.New("the sign-in is late, was used, or began in another browser")
	// ErrProvider is an identity provider that didn't sign the person in.
	ErrProvider = errors.New("the identity provider refused the sign-in")
	// ErrSignUpRefused is a new identity the sign-up policy doesn't admit.
	ErrSignUpRefused = errors.New("the sign-up policy refuses this identity")
	// ErrUnauthenticated is a credential that signs nobody in.
	ErrUnauthenticated = errors.New("the credential signs nobody in")
	// ErrSeedOff is a seeded sign-in on an installation whose seeding is off.
	ErrSeedOff = errors.New("seeded sign-in is off")
	// ErrSSHKeyTaken is an SSH key a user holds already, its adder or another: a key names one user.
	ErrSSHKeyTaken = errors.New("the SSH key is taken")
)

// ValidationError is input the domain refuses: Field names what, Code why, in the API's terms.
type ValidationError struct {
	Field, Code, Message string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// EmailTakenError is a new identity whose verified email another user already holds; Issuer names the provider that
// user signs in with, for the page to say.
type EmailTakenError struct {
	Email  string
	Issuer string
}

func (e *EmailTakenError) Error() string {
	return fmt.Sprintf("another user holds %s, signed in through %s", e.Email, e.Issuer)
}

// Is makes an EmailTakenError an ErrSignUpRefused too.
func (e *EmailTakenError) Is(target error) bool {
	return target == ErrSignUpRefused
}
