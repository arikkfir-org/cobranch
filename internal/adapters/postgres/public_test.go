package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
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

// TestVisibility follows Acme and website through turning public and private, in order: website can't turn public
// before Acme, Acme turning public bumps its version once, and Acme turning private takes website with it, each change
// an event.
func TestVisibility(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	acme, err := f.s.ByID(ctx, f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	setAcme := func(visibility orgs.Visibility, version int64) func() error {
		return func() error {
			_, err := f.s.SetVisibility(ctx, f.olivia, f.acme.ID, visibility, version)
			return err
		}
	}
	setWebsite := func(visibility repos.Visibility) func() error {
		return func() error { return f.r.SetVisibility(ctx, f.olivia, f.website, visibility) }
	}
	for _, tt := range []visibilityStep{
		{name: "website before Acme", run: setWebsite(repos.VisibilityPublic), wantErr: repos.ErrOrganizationPrivate,
			acme: orgs.VisibilityPrivate, acmeVersion: acme.Version, website: repos.VisibilityPrivate},
		{name: "Acme public", run: setAcme(orgs.VisibilityPublic, acme.Version),
			acme: orgs.VisibilityPublic, acmeVersion: acme.Version + 1, website: repos.VisibilityPrivate, events: []string{"org.visibility_changed"}},
		{name: "Acme public again", run: setAcme(orgs.VisibilityPublic, orgs.AnyVersion),
			acme: orgs.VisibilityPublic, acmeVersion: acme.Version + 1, website: repos.VisibilityPrivate},
		{name: "Acme private from the version before", run: setAcme(orgs.VisibilityPrivate, acme.Version), wantErr: orgs.ErrChanged,
			acme: orgs.VisibilityPublic, acmeVersion: acme.Version + 1, website: repos.VisibilityPrivate},
		{name: "website public", run: setWebsite(repos.VisibilityPublic),
			acme: orgs.VisibilityPublic, acmeVersion: acme.Version + 1, website: repos.VisibilityPublic, events: []string{"repo.visibility_changed"}},
		{name: "Acme private, with website", run: setAcme(orgs.VisibilityPrivate, acme.Version+1),
			acme: orgs.VisibilityPrivate, acmeVersion: acme.Version + 2, website: repos.VisibilityPrivate, events: []string{"org.visibility_changed", "repo.visibility_changed"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkVisibilityStep(ctx, t, f, tt)
		})
	}
}

// visibilityStep is a change of visibility and what follows from it: the error it answers, Acme's and website's
// visibilities and Acme's version since, and the events it recorded.
type visibilityStep struct {
	name        string
	run         func() error
	wantErr     error
	acme        orgs.Visibility
	acmeVersion int64
	website     repos.Visibility
	events      []string
}

// checkVisibilityStep runs tt and holds the store's answers to it.
func checkVisibilityStep(ctx context.Context, t *testing.T, f *repoFixture, tt visibilityStep) {
	t.Helper()
	before := visibilityEvents(ctx, t, f)
	if err := tt.run(); !errors.Is(err, tt.wantErr) {
		t.Fatalf("error = %v, want %v", err, tt.wantErr)
	}
	acme, err := f.s.BySlug(ctx, "acme")
	if err != nil || acme.Visibility != tt.acme || acme.Version != tt.acmeVersion {
		t.Errorf("Acme = %s at %d, %v; want %s at %d", acme.Visibility, acme.Version, err, tt.acme, tt.acmeVersion)
	}
	website, err := f.r.ByID(ctx, f.website.ID)
	if err != nil || website.Visibility != tt.website {
		t.Errorf("website = %s, %v; want %s", website.Visibility, err, tt.website)
	}
	if events := visibilityEvents(ctx, t, f)[len(before):]; !slices.Equal(events, tt.events) {
		t.Errorf("events = %v, want %v", events, tt.events)
	}
}

// visibilityEvents lists the kinds of the visibility events recorded, oldest first.
func visibilityEvents(ctx context.Context, t *testing.T, f *repoFixture) []string {
	t.Helper()
	rows, err := f.pool.Query(ctx, "SELECT kind FROM events WHERE kind LIKE '%.visibility_changed' ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	kinds, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return kinds
}

// TestPublicAccessSetting checks that the store reads the installation's setting as the Back-office writes it.
func TestPublicAccessSetting(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	for _, want := range []orgs.PublicAccess{orgs.PublicAccessForbidden, orgs.PublicAccessAllowed, orgs.PublicAccessForbidden} {
		stored, err := f.s.InstallationSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		stored.PublicAccess = want
		if written, err := f.s.ChangeInstallationSettings(ctx, f.olivia, stored, now); err != nil || written.PublicAccess != want {
			t.Fatalf("ChangeInstallationSettings() = %s, %v; want %s", written.PublicAccess, err, want)
		}
		for name, read := range map[string]func(context.Context) (orgs.PublicAccess, error){"OrgStore": f.s.PublicAccess, "RepoStore": f.r.PublicAccess} {
			if got, err := read(ctx); err != nil || got != want {
				t.Errorf("%s.PublicAccess() = %s, %v; want %s", name, got, err, want)
			}
		}
	}
}

// TestPublicArtifacts follows two of website's artifacts through public access, in order: Olivia opens her plan to
// everyone and leaves her notes closed; everyone reads the plan only while the installation allows public access and
// website, in a public Acme, is public too.
func TestPublicArtifacts(t *testing.T) {
	t.Parallel()
	f := newArtifactFixture(t)
	ctx := context.Background()
	plan, notes := f.create(t, f.olivia, "Plan", artifacts.ReachNone, uuid.Nil), f.create(t, f.olivia, "Notes", artifacts.ReachNone, uuid.Nil)
	opened, err := f.store.Update(ctx, f.olivia, plan.ID, plan.Version, artifacts.Changes{Title: plan.Title, RepositoryAccess: artifacts.ReachNone,
		OrganizationAccess: artifacts.ReachNone, PublicAccess: artifacts.ReachView})
	if err != nil || opened.PublicAccess != artifacts.ReachView || notes.PublicAccess != artifacts.ReachNone {
		t.Fatalf("Update() = %+v, %v; notes open to %q", opened, err, notes.PublicAccess)
	}
	exec(ctx, t, f.pool, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'organization', $3, 'grant'), ($1, $4, 'repository', $5, 'grant')",
		auth.AnonymousID, auth.RoleVisitor, f.acme.ID, auth.RolePublicReader, f.website.ID)
	read := []string{"artifacts.list", "artifacts.read"}
	for _, step := range []struct {
		name      string
		statement string
		onPlan    []string
		listed    []uuid.UUID
	}{
		{name: "the installation forbids public access"},
		{name: "the installation allows it", statement: "UPDATE installation_settings SET public_access = 'allowed'", onPlan: read, listed: []uuid.UUID{plan.ID}},
		{name: "website private again", statement: "DELETE FROM grants WHERE principal_id = '" + auth.AnonymousID.String() + "' AND scope = 'repository'"},
	} {
		if step.statement != "" {
			exec(ctx, t, f.pool, step.statement)
		}
		for id, want := range map[uuid.UUID][]string{plan.ID: step.onPlan, notes.ID: nil} {
			if got, err := f.orgs.Public(ctx, auth.ScopeArtifact, id); err != nil || !slices.Equal(got, want) {
				t.Errorf("%s: Public(artifact %s) = %v, %v, want %v", step.name, id, got, err, want)
			}
		}
		for repoID, want := range map[uuid.UUID][]uuid.UUID{uuid.Nil: step.listed, f.website.ID: step.listed, f.secret.ID: nil} {
			if got, err := f.orgs.PublicArtifacts(ctx, f.acme.ID, repoID); err != nil || !slices.Equal(got, want) {
				t.Errorf("%s: PublicArtifacts(%s) = %v, %v, want %v", step.name, repoID, got, err, want)
			}
		}
	}
}
