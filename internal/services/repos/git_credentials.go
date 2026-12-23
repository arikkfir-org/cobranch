package repos

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
)

// GitCredentials makes Git credentials once the service checked that their caller may get them: auth.Service.
type GitCredentials interface {
	IssueGitCredential(ctx context.Context, a auth.Authentication, orgID, repoID uuid.UUID, access auth.GitAccess) (auth.GitCredential, string,
		error)
}

// WithGitCredentials makes Git credentials with g; without it, CreateGitCredential makes none.
func (s *Service) WithGitCredentials(g GitCredentials) *Service {
	s.gitCredentials = g
	return s
}

// CreateGitCredential makes a Git credential of access for the repository, a password for its Git over HTTPS alone that
// acts as v, through the credential the request ctx came with, for an hour at most, and returns it with its secret,
// shown this once. It takes access's permission there, repo.read to read and repo.push to write, as v holds it of its
// own: a visitor, who reads only what anyone may, gets none, since it needs none to clone a public repository.
// ErrNotFound without repo.read; auth.ErrForbidden without the permission, or through a credential that makes none (a
// Git credential); auth.ErrGitCredentialLimit when v holds auth.GitCredentialLimit live ones for the repository.
func (s *Service) CreateGitCredential(ctx context.Context, v Viewer, repoID uuid.UUID, access auth.GitAccess) (_ auth.GitCredential, _ string,
	err error) {
	ctx, span := tracer.Start(ctx, "repos.Service.CreateGitCredential", trace.WithAttributes(
		attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.git_credential.access", string(access)),
		attribute.String("enduser.id", v.ID.String())))
	defer span.End()
	defer func() { record(span, err) }()
	permission := access.Permission()
	repo, _, err := s.require(ctx, v, repoID, permission)
	if err != nil {
		return auth.GitCredential{}, "", err
	}
	own, err := s.authz.Own(ctx, v.ID, auth.ScopeRepository, repo.ID)
	if err != nil {
		return auth.GitCredential{}, "", fmt.Errorf("reading the viewer's own permissions: %w", err)
	}
	if !slices.Contains(own, permission) {
		return auth.GitCredential{}, "", fmt.Errorf("%w: %s of the viewer's own on the repository", auth.ErrForbidden, permission)
	}
	a, ok := auth.Viewer(ctx)
	if !ok || a.User.ID != v.ID {
		return auth.GitCredential{}, "", fmt.Errorf("%w: the request carries no credential of the viewer's", auth.ErrForbidden)
	}
	if s.gitCredentials == nil {
		return auth.GitCredential{}, "", fmt.Errorf("%w: this server makes no Git credentials", auth.ErrForbidden)
	}
	credential, secret, err := s.gitCredentials.IssueGitCredential(ctx, a, repo.OrgID, repo.ID, access)
	if err != nil {
		return auth.GitCredential{}, "", fmt.Errorf("making the Git credential: %w", err)
	}
	span.SetAttributes(attribute.String("cobranch.git_credential.id", credential.ID.String()))
	return credential, secret, nil
}
