package orgs_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// TestVisits tells a visitor of Acme, made public, from a caller who holds something of their own there: Nia, who
// belongs nowhere, visits it until she holds any of what visitors read on one of its private repositories, website,
// whether through a grant or through a token that lists only some of it; Gwen, a Guest, never does, and nobody visits
// Acme while it is private but Anonymous.
func TestVisits(t *testing.T) {
	// triager is a role of Acme's own for website, as an Owner may write: issues and code, no writes.
	triager := orgs.Role{ID: uuid.New(), Name: "Triager", Permissions: []string{"issues.read", "repo.read"}}
	website := uuid.New()
	listing := func(permissions ...string) func(ctx context.Context, v orgs.Viewer) context.Context {
		return func(ctx context.Context, v orgs.Viewer) context.Context {
			return auth.WithViewer(ctx, auth.Authentication{User: auth.User{Principal: v.Principal},
				Credential: auth.Credential{Kind: auth.CredentialPersonalToken, PrincipalID: v.ID, Permissions: permissions}})
		}
	}
	tests := []struct {
		name        string
		viewer      func(f *fixture) orgs.Viewer
		role        uuid.UUID // Nia's role on website, if any
		ctx         func(ctx context.Context, v orgs.Viewer) context.Context
		private     bool
		wantVisitor bool
	}{
		{name: "anonymous", viewer: func(*fixture) orgs.Viewer { return orgs.Viewer{Principal: auth.Anonymous} }, wantVisitor: true},
		{name: "anonymous at a private organization", viewer: func(*fixture) orgs.Viewer { return orgs.Viewer{Principal: auth.Anonymous} },
			private: true, wantVisitor: true},
		{name: "an outsider", viewer: func(f *fixture) orgs.Viewer { return f.nia }, wantVisitor: true},
		{name: "an outsider at a private organization", viewer: func(f *fixture) orgs.Viewer { return f.nia }, private: true},
		{name: "a Guest", viewer: func(f *fixture) orgs.Viewer { return f.gwen }},
		{name: "a Reader of a private repository", viewer: func(f *fixture) orgs.Viewer { return f.nia }, role: auth.RoleReader},
		{name: "a token that lists issues.read alone", viewer: func(f *fixture) orgs.Viewer { return f.nia }, role: triager.ID,
			ctx: listing("issues.read")},
		{name: "an artifact lister", viewer: func(f *fixture) orgs.Viewer { return f.nia }, role: auth.RoleArtifactLister},
		{name: "an artifact viewer", viewer: func(f *fixture) orgs.Viewer { return f.nia }, role: auth.RoleArtifactViewer},
		{name: "a token that lists none of what visitors read", viewer: func(f *fixture) orgs.Viewer { return f.nia }, role: triager.ID,
			ctx: listing("repo.push"), wantVisitor: true},
		{name: "a Secret reader, who reads nothing visitors do", viewer: func(f *fixture) orgs.Viewer { return f.nia },
			role: auth.RoleSecretReader, wantVisitor: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.store.RepositoryRoles = append(f.store.RepositoryRoles, triager)
			f.store.Repos[website] = f.acme.ID
			if tt.role != uuid.Nil {
				f.store.Grant(f.nia.ID, tt.role, auth.ScopeRepository, website)
			}
			org := f.acme
			if !tt.private {
				org.Visibility = orgs.VisibilityPublic
			}
			v, ctx := tt.viewer(f), t.Context()
			if tt.ctx != nil {
				ctx = tt.ctx(ctx, v)
			}
			if got, err := f.service.Visits(ctx, v, org); err != nil || got != tt.wantVisitor {
				t.Errorf("Visits() = %v, %v, want %v", got, err, tt.wantVisitor)
			}
		})
	}
}
