package graphql

import (
	"context"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// Sessions is what the API needs of sign-in's service: the viewer's sessions, personal tokens, connected apps and SSH
// keys, and revoking or ending one, their preferences, and their username.
type Sessions interface {
	Sessions(ctx context.Context, userID uuid.UUID) ([]auth.Session, error)
	Revoke(ctx context.Context, userID, id uuid.UUID) error
	CreateToken(ctx context.Context, a auth.Authentication, in auth.TokenInput) (auth.Credential, string, error)
	Tokens(ctx context.Context, userID uuid.UUID) ([]auth.Credential, error)
	SetTokenPermissions(ctx context.Context, a auth.Authentication, id uuid.UUID, version int64, permissions []string) (auth.Credential, error)
	RevokeToken(ctx context.Context, userID, id uuid.UUID) error
	ConnectedApps(ctx context.Context, userID uuid.UUID) ([]auth.OAuthGrant, error)
	EndConnectedApp(ctx context.Context, userID, id uuid.UUID) error
	AddSSHKey(ctx context.Context, a auth.Authentication, in auth.SSHKeyInput) (auth.Credential, error)
	SSHKeys(ctx context.Context, userID uuid.UUID) ([]auth.Credential, error)
	DeleteSSHKey(ctx context.Context, a auth.Authentication, id uuid.UUID) error
	Preferences(ctx context.Context, a auth.Authentication) (auth.Preferences, error)
	UpdatePreferences(ctx context.Context, a auth.Authentication, p auth.PreferencesPatch) (auth.Preferences, error)
	ChangeUsername(ctx context.Context, a auth.Authentication, version int64, username string) (auth.User, error)
	UsernameTaken(ctx context.Context, a auth.Authentication, username string) (string, bool, error)
}

// Resolver resolves api/graphql/'s schema. gqlgen generates its methods' stubs into <schema>.resolvers.go and keeps
// their bodies when it regenerates.
type Resolver struct {
	// Version is the version the server was built as.
	Version string
	// Sessions is sign-in's service.
	Sessions Sessions
	// Orgs is the organizations' service.
	Orgs Organizations
	// Repos is the repositories' service.
	Repos Repositories
	// Code is the service of the repositories' code.
	Code Code
	// IssueService is the organizations' issues' service: Issues would clash with Organization's field's resolver.
	IssueService Issues
	// Chats is the service of the branches' chats.
	Chats Chats
	// Agents is the service of the organizations' agents and their tasks.
	Agents Agents
	// Secrets is the service of the organizations' and repositories' secrets.
	Secrets Secrets
	// Mirrors is the service of the repositories' mirrors.
	Mirrors Mirrors
	// Publication is the service of the repositories' publication checks.
	Publication Publication
	// Artifacts is the service of the repositories' artifacts.
	Artifacts Artifacts
	// Overview is the service of the organizations' figures.
	Overview Overview
	// Webhooks is the service of the organizations' and repositories' webhooks; nil serves none.
	Webhooks Webhooks
	// Reviewers is the service of the organizations' and repositories' reviewers; nil serves none.
	Reviewers Reviewers
}
