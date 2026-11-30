package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// TestOrgStorePublic follows Acme and its repository website through public access, in order: Anonymous's grants
// count for nothing while the installation forbids public access, website's only while Acme is public too, and the
// repository secret, which Anonymous holds nothing on, never.
func TestOrgStorePublic(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	exec(ctx, t, f.pool, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'organization', $3, 'grant'), ($1, $4, 'repository', $5, 'grant')",
		auth.AnonymousID, auth.RoleVisitor, f.acme.ID, auth.RolePublicReader, f.website.ID)
	tests := []publicCase{
		{name: "the installation forbids public access"},
		{name: "the installation allows it", statement: "UPDATE installation_settings SET public_access = 'allowed'",
			atAcme: []string{"org.view"}, onWebsite: []string{"issues.read", "repo.read"}, readable: []uuid.UUID{f.website.ID}},
		{name: "Acme private again", statement: "DELETE FROM grants WHERE principal_id = '" + auth.AnonymousID.String() + "' AND scope = 'organization'"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.statement != "" {
				exec(ctx, t, f.pool, tt.statement)
			}
			checkPublic(ctx, t, f, tt)
		})
	}
}

// publicCase is a statement that changes what is public, and what the store then answers: what everyone holds at Acme
// and on website, and which repositories everyone reads.
type publicCase struct {
	name              string
	statement         string
	atAcme, onWebsite []string
	readable          []uuid.UUID
}

// checkPublic holds the store's answers to tt: at Acme and on website as tt says, nothing on secret or at any other
// scope, and tt's readable repositories for the permissions Public reader gives, none for others.
func checkPublic(ctx context.Context, t *testing.T, f *repoFixture, tt publicCase) {
	t.Helper()
	for _, c := range []struct {
		scope   auth.Scope
		scopeID uuid.UUID
		want    []string
	}{{auth.ScopeOrganization, f.acme.ID, tt.atAcme}, {auth.ScopeRepository, f.website.ID, tt.onWebsite},
		{auth.ScopeRepository, f.secret.ID, nil}, {auth.ScopeSecret, f.website.ID, nil}} {
		if got, err := f.s.Public(ctx, c.scope, c.scopeID); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("Public(%s %s) = %v, %v, want %v", c.scope, c.scopeID, got, err, c.want)
		}
	}
	for permission, want := range map[string][]uuid.UUID{"repo.read": tt.readable, "issues.read": tt.readable, "repo.push": nil} {
		if got, err := f.s.PublicRepositories(ctx, f.acme.ID, permission); err != nil || !slices.Equal(got, want) {
			t.Errorf("PublicRepositories(%s) = %v, %v, want %v", permission, got, err, want)
		}
	}
}

// TestAnonymousRolesHeldApart checks that the database keeps Visitor and Public reader to Anonymous, each at its own
// scope, and Anonymous to them; that every role reading an organization sees it; and that neither role is listed for
// anyone to grant.
func TestAnonymousRolesHeldApart(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	insertGrant := "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, $3, $4, 'grant')"
	tests := []struct {
		name       string
		statement  string
		args       []any
		constraint string
	}{
		{name: "Anonymous holding Member", statement: insertGrant, args: []any{auth.AnonymousID, auth.RoleMember, "organization", f.acme.ID}, constraint: "grants_anonymous"},
		{name: "Anonymous holding Reader", statement: insertGrant, args: []any{auth.AnonymousID, auth.RoleReader, "repository", f.website.ID}, constraint: "grants_anonymous"},
		{name: "someone else holding Visitor", statement: insertGrant, args: []any{f.max, auth.RoleVisitor, "organization", f.acme.ID}, constraint: "grants_anonymous"},
		{name: "someone else holding Public reader", statement: insertGrant, args: []any{f.max, auth.RolePublicReader, "repository", f.website.ID}, constraint: "grants_anonymous"},
		{name: "Visitor on a repository", statement: insertGrant, args: []any{auth.AnonymousID, auth.RoleVisitor, "repository", f.website.ID}, constraint: "grants_anonymous"},
		{name: "Public reader at an organization", statement: insertGrant, args: []any{auth.AnonymousID, auth.RolePublicReader, "organization", f.acme.ID}, constraint: "grants_anonymous"},
		{name: "a role reading an organization it doesn't see", statement: "INSERT INTO roles (id, scope, org_id, name, description, permissions) VALUES ($1, 'organization', $2, 'Blind', '', '{org.read}')",
			args: []any{uuid.New(), f.acme.ID}, constraint: "roles_org_view"},
		{name: "Anonymous holding Visitor", statement: insertGrant, args: []any{auth.AnonymousID, auth.RoleVisitor, "organization", f.acme.ID}},
		{name: "Anonymous holding Public reader", statement: insertGrant, args: []any{auth.AnonymousID, auth.RolePublicReader, "repository", f.website.ID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.pool.Exec(ctx, tt.statement, tt.args...)
			var pgErr *pgconn.PgError
			switch {
			case tt.constraint == "" && err != nil:
				t.Errorf("Exec() = %v, want it to succeed", err)
			case tt.constraint != "" && (!errors.As(err, &pgErr) || pgErr.ConstraintName != tt.constraint):
				t.Errorf("Exec() = %v, want constraint %s to refuse it", err, tt.constraint)
			}
		})
	}
	orgRoles, err := f.s.Roles(ctx, f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	repoRoles, err := f.r.Roles(ctx, f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(slices.Concat(orgRoles, repoRoles), func(r orgs.Role) bool { return slices.Contains(auth.AnonymousRoles, r.ID) }); i >= 0 {
		t.Errorf("the roles listed for granting hold %s", slices.Concat(orgRoles, repoRoles)[i].Name)
	}
}
