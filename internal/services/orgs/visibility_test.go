package orgs_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// setVisibility turns Acme to visibility as v, from the version it is at, and checks that it answers Acme with
// visibility and version, and that a read of Acme agrees.
func setVisibility(ctx context.Context, f *fixture, v orgs.Viewer, visibility orgs.Visibility, wantVersion int64) error {
	org, err := f.service.SetVisibility(ctx, v, f.acme.ID, orgs.AnyVersion, visibility)
	if err != nil {
		return got(err)
	}
	read, err := f.service.Get(ctx, v, "acme")
	if err != nil {
		return got(err)
	}
	if org.Visibility != visibility || org.Version != wantVersion || read.Visibility != visibility || read.Version != wantVersion {
		return fmt.Errorf("answered %s at %d, read %s at %d, want %s at %d", org.Visibility, org.Version, read.Visibility, read.Version, visibility, wantVersion)
	}
	return nil
}

func TestSetVisibility(t *testing.T) {
	allow := func(f *fixture) { f.store.AllowPublicAccess(true) }
	publicRepository := func(f *fixture) {
		repo := uuid.New()
		f.store.Repos[repo] = f.acme.ID
		f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
		f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, repo)
	}
	runCases(t, []testCase{
		{name: "an Owner turns it public where the installation allows it", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			return setVisibility(ctx, f, f.olivia, orgs.VisibilityPublic, 2)
		}, wantEvents: []string{"org.visibility_changed"}},
		{name: "public twice changes nothing the second time", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			if err := setVisibility(ctx, f, f.olivia, orgs.VisibilityPublic, 2); err != nil {
				return err
			}
			return setVisibility(ctx, f, f.olivia, orgs.VisibilityPublic, 2)
		}, wantEvents: []string{"org.visibility_changed"}},
		{name: "the installation forbids public access", run: func(ctx context.Context, f *fixture) error {
			_, err := f.service.SetVisibility(ctx, f.olivia, f.acme.ID, orgs.AnyVersion, orgs.VisibilityPublic)
			return got(err)
		}, wantErr: orgs.ErrPublicAccessForbidden},
		{name: "private while the installation forbids public access, with its repositories", run: func(ctx context.Context, f *fixture) error {
			publicRepository(f)
			if err := setVisibility(ctx, f, f.olivia, orgs.VisibilityPrivate, 2); err != nil {
				return err
			}
			if i := slices.IndexFunc(f.store.Grants, func(g orgstest.Grant) bool { return g.Principal == auth.AnonymousID }); i >= 0 {
				return fmt.Errorf("Anonymous still holds %v", f.store.Grants[i])
			}
			return nil
		}, wantEvents: []string{"org.visibility_changed"}},
		{name: "a Member", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			_, err := f.service.SetVisibility(ctx, f.max, f.acme.ID, orgs.AnyVersion, orgs.VisibilityPublic)
			return got(err)
		}, wantErr: auth.ErrForbidden},
		{name: "someone outside it", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			_, err := f.service.SetVisibility(ctx, f.nia, f.acme.ID, orgs.AnyVersion, orgs.VisibilityPublic)
			return got(err)
		}, wantErr: orgs.ErrNotFound},
		{name: "internal, which an organization isn't", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			_, err := f.service.SetVisibility(ctx, f.olivia, f.acme.ID, orgs.AnyVersion, "internal")
			return got(err)
		}, wantCode: "visibility.invalid"},
		{name: "a version it changed since", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			_, err := f.service.SetVisibility(ctx, f.olivia, f.acme.ID, f.acme.Version+1, orgs.VisibilityPublic)
			return got(err)
		}, wantErr: orgs.ErrChanged},
	})
}

// TestSetVisibilityChecks checks that an organization turns public only while the newest publication check of its own
// content clears it, and that one already public, or turning private, doesn't ask.
func TestSetVisibilityChecks(t *testing.T) {
	allow := func(f *fixture) { f.store.AllowPublicAccess(true) }
	runCases(t, []testCase{
		{name: "its publication check doesn't clear it", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			f.checks[f.acme.ID] = "the newest check is stale"
			_, err := f.service.SetVisibility(ctx, f.olivia, f.acme.ID, orgs.AnyVersion, orgs.VisibilityPublic)
			return got(err)
		}, wantErr: orgs.ErrNotCleared},
		{name: "a repository's check doesn't hold it back", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			f.checks[uuid.New()] = "the newest check failed"
			return setVisibility(ctx, f, f.olivia, orgs.VisibilityPublic, 2)
		}, wantEvents: []string{"org.visibility_changed"}},
		{name: "public again once its check went stale changes nothing", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			if err := setVisibility(ctx, f, f.olivia, orgs.VisibilityPublic, 2); err != nil {
				return err
			}
			f.checks[f.acme.ID] = "the newest check is stale"
			return setVisibility(ctx, f, f.olivia, orgs.VisibilityPublic, 2)
		}, wantEvents: []string{"org.visibility_changed"}},
		{name: "private whatever its check", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			if err := setVisibility(ctx, f, f.olivia, orgs.VisibilityPublic, 2); err != nil {
				return err
			}
			f.checks[f.acme.ID] = "the newest check is stale"
			return setVisibility(ctx, f, f.olivia, orgs.VisibilityPrivate, 3)
		}, wantEvents: []string{"org.visibility_changed", "org.visibility_changed"}},
		{name: "nothing checks what it would publish", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			s := orgs.NewService(f.store, auth.NewAuthorizer(f.store))
			_, err := s.SetVisibility(ctx, f.olivia, f.acme.ID, orgs.AnyVersion, orgs.VisibilityPublic)
			return got(err)
		}, wantErr: orgs.ErrNotCleared},
	})
}

func TestInstallation(t *testing.T) {
	for _, tt := range []struct {
		name    string
		allowed bool
		want    orgs.PublicAccess
	}{
		{name: "forbidden by default", want: orgs.PublicAccessForbidden},
		{name: "allowed", allowed: true, want: orgs.PublicAccessAllowed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.allowed {
				f.store.AllowPublicAccess(true)
			}
			if got, err := f.service.Installation(t.Context()); err != nil || got.PublicAccess != tt.want {
				t.Errorf("Installation() = %v, %v, want %s", got, err, tt.want)
			}
		})
	}
}

// TestPreview checks that whoever may turn an organization public previews it as a visitor, where it can turn public,
// whatever its publication checks say, and that nobody else does.
func TestPreview(t *testing.T) {
	allow := func(f *fixture) { f.store.AllowPublicAccess(true) }
	preview := func(ctx context.Context, f *fixture, v orgs.Viewer) error {
		p, err := f.service.Preview(ctx, v, f.acme.ID)
		if err != nil {
			return got(err)
		}
		if want := (auth.Preview{OrgID: f.acme.ID}); p != want {
			return fmt.Errorf("previews %v, want %v", p, want)
		}
		return nil
	}
	runCases(t, []testCase{
		{name: "an Owner, where the installation allows public access, without a check", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			return preview(ctx, f, f.olivia)
		}},
		{name: "the installation forbids public access", run: func(ctx context.Context, f *fixture) error {
			return preview(ctx, f, f.olivia)
		}, wantErr: auth.ErrForbidden},
		{name: "a Member", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			return preview(ctx, f, f.max)
		}, wantErr: auth.ErrForbidden},
		{name: "someone outside it", run: func(ctx context.Context, f *fixture) error {
			allow(f)
			return preview(ctx, f, f.nia)
		}, wantErr: orgs.ErrNotFound},
	})
}
