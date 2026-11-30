package repos_test

import (
	"context"
	"fmt"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// setVisibility turns website to visibility as v, and checks that it answers website as want and that a read of it
// agrees.
func setVisibility(ctx context.Context, f *fixture, v repos.Viewer, visibility, want repos.Visibility) error {
	repo, err := f.service.SetVisibility(ctx, v, f.website.ID, visibility)
	if err != nil {
		return got(err)
	}
	read, _, err := f.service.ByID(ctx, v, f.website.ID)
	if err != nil {
		return got(err)
	}
	if repo.Visibility != want || read.Visibility != want {
		return fmt.Errorf("answered %s, read %s, want %s", repo.Visibility, read.Visibility, want)
	}
	return nil
}

func TestSetVisibility(t *testing.T) {
	// public allows public access and makes Acme public.
	public := func(f *fixture) {
		f.orgs.AllowPublicAccess(true)
		f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	}
	runCases(t, []testCase{
		{name: "a Maintainer turns it public in a public organization", run: func(ctx context.Context, f *fixture) error {
			public(f)
			return setVisibility(ctx, f, f.olivia, repos.VisibilityPublic, repos.VisibilityPublic)
		}, wantEvents: []string{"repo.visibility_changed"}},
		{name: "private again leaves it internal, since Rita's role reads it", run: func(ctx context.Context, f *fixture) error {
			public(f)
			if err := setVisibility(ctx, f, f.olivia, repos.VisibilityPublic, repos.VisibilityPublic); err != nil {
				return err
			}
			return setVisibility(ctx, f, f.olivia, repos.VisibilityPrivate, repos.VisibilityInternal)
		}, wantEvents: []string{"repo.visibility_changed", "repo.visibility_changed"}},
		{name: "a private organization", run: func(ctx context.Context, f *fixture) error {
			f.orgs.AllowPublicAccess(true)
			_, err := f.service.SetVisibility(ctx, f.olivia, f.website.ID, repos.VisibilityPublic)
			return got(err)
		}, wantErr: repos.ErrOrganizationPrivate},
		{name: "the installation forbids public access", run: func(ctx context.Context, f *fixture) error {
			f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
			_, err := f.service.SetVisibility(ctx, f.olivia, f.website.ID, repos.VisibilityPublic)
			return got(err)
		}, wantErr: orgs.ErrPublicAccessForbidden},
		{name: "private while the installation forbids public access", run: func(ctx context.Context, f *fixture) error {
			f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
			return setVisibility(ctx, f, f.olivia, repos.VisibilityPrivate, repos.VisibilityInternal)
		}, wantEvents: []string{"repo.visibility_changed"}},
		{name: "private when it is private already changes nothing", run: func(ctx context.Context, f *fixture) error {
			return setVisibility(ctx, f, f.olivia, repos.VisibilityPrivate, repos.VisibilityInternal)
		}},
		{name: "a Developer, without repo.manage", run: func(ctx context.Context, f *fixture) error {
			public(f)
			_, err := f.service.SetVisibility(ctx, f.max, f.website.ID, repos.VisibilityPublic)
			return got(err)
		}, wantErr: auth.ErrForbidden},
		{name: "someone who doesn't read it", run: func(ctx context.Context, f *fixture) error {
			public(f)
			_, err := f.service.SetVisibility(ctx, f.nia, f.website.ID, repos.VisibilityPublic)
			return got(err)
		}, wantErr: repos.ErrNotFound},
		{name: "internal, which nobody sets", run: func(ctx context.Context, f *fixture) error {
			public(f)
			_, err := f.service.SetVisibility(ctx, f.olivia, f.website.ID, repos.VisibilityInternal)
			return got(err)
		}, wantCode: "visibility.invalid"},
	})
}

// TestSetVisibilityChecks checks that a repository turns public only while its newest publication check clears it,
// and that one already public, or turning private, doesn't ask.
func TestSetVisibilityChecks(t *testing.T) {
	// public allows public access and makes Acme public.
	public := func(f *fixture) {
		f.orgs.AllowPublicAccess(true)
		f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	}
	runCases(t, []testCase{
		{name: "its publication check doesn't clear it", run: func(ctx context.Context, f *fixture) error {
			public(f)
			f.checks[f.website.ID] = "2 of the newest check's findings are neither fixed nor dismissed"
			_, err := f.service.SetVisibility(ctx, f.olivia, f.website.ID, repos.VisibilityPublic)
			return got(err)
		}, wantErr: orgs.ErrNotCleared},
		{name: "another repository's check doesn't hold it back", run: func(ctx context.Context, f *fixture) error {
			public(f)
			f.checks[f.secret.ID] = "the newest check failed"
			return setVisibility(ctx, f, f.olivia, repos.VisibilityPublic, repos.VisibilityPublic)
		}, wantEvents: []string{"repo.visibility_changed"}},
		{name: "public again once its check went stale changes nothing", run: func(ctx context.Context, f *fixture) error {
			public(f)
			if err := setVisibility(ctx, f, f.olivia, repos.VisibilityPublic, repos.VisibilityPublic); err != nil {
				return err
			}
			f.checks[f.website.ID] = "what the newest check read changed after it read it"
			return setVisibility(ctx, f, f.olivia, repos.VisibilityPublic, repos.VisibilityPublic)
		}, wantEvents: []string{"repo.visibility_changed"}},
		{name: "private whatever its check", run: func(ctx context.Context, f *fixture) error {
			public(f)
			if err := setVisibility(ctx, f, f.olivia, repos.VisibilityPublic, repos.VisibilityPublic); err != nil {
				return err
			}
			f.checks[f.website.ID] = "what the newest check read changed after it read it"
			return setVisibility(ctx, f, f.olivia, repos.VisibilityPrivate, repos.VisibilityInternal)
		}, wantEvents: []string{"repo.visibility_changed", "repo.visibility_changed"}},
		{name: "nothing checks what it would publish", run: func(ctx context.Context, f *fixture) error {
			public(f)
			s := repos.NewService(f.store, auth.NewAuthorizer(f.orgs))
			_, err := s.SetVisibility(ctx, f.olivia, f.website.ID, repos.VisibilityPublic)
			return got(err)
		}, wantErr: orgs.ErrNotCleared},
	})
}

// TestPreview checks that whoever may turn a repository public previews it as a visitor, in a public organization,
// whatever its publication checks say, and that nobody else does.
func TestPreview(t *testing.T) {
	public := func(f *fixture) {
		f.orgs.AllowPublicAccess(true)
		f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	}
	preview := func(ctx context.Context, f *fixture, v repos.Viewer) error {
		p, err := f.service.Preview(ctx, v, f.website.ID)
		if err != nil {
			return got(err)
		}
		if want := (auth.Preview{OrgID: f.acme.ID, RepoID: f.website.ID}); p != want {
			return fmt.Errorf("previews %v, want %v", p, want)
		}
		return nil
	}
	runCases(t, []testCase{
		{name: "a Maintainer, in a public organization, without a check", run: func(ctx context.Context, f *fixture) error {
			public(f)
			return preview(ctx, f, f.olivia)
		}},
		{name: "a private organization", run: func(ctx context.Context, f *fixture) error {
			f.orgs.AllowPublicAccess(true)
			return preview(ctx, f, f.olivia)
		}, wantErr: auth.ErrForbidden},
		{name: "the installation forbids public access", run: func(ctx context.Context, f *fixture) error {
			f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
			return preview(ctx, f, f.olivia)
		}, wantErr: auth.ErrForbidden},
		{name: "a Developer, without repo.manage", run: func(ctx context.Context, f *fixture) error {
			public(f)
			return preview(ctx, f, f.max)
		}, wantErr: auth.ErrForbidden},
		{name: "someone who doesn't read it", run: func(ctx context.Context, f *fixture) error {
			public(f)
			return preview(ctx, f, f.nia)
		}, wantErr: repos.ErrNotFound},
	})
}
