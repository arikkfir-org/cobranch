package repos_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

func TestDelete(t *testing.T) {
	runCases(t, []testCase{
		{name: "a Maintainer deletes it, which frees its slugs and drops the grants on it", run: func(ctx context.Context, f *fixture) error {
			if err := f.service.Delete(ctx, f.olivia, f.website.ID); err != nil {
				return got(err)
			}
			for _, slug := range []string{"website", "site"} {
				if r, _, err := f.service.Get(ctx, f.olivia, f.acme.ID, slug); !errors.Is(err, repos.ErrNotFound) {
					return fmt.Errorf("%s found %+v (%w), want none", slug, r, err)
				}
			}
			for _, g := range f.orgs.Grants {
				if g.Scope == auth.ScopeRepository && g.ScopeID == f.website.ID {
					return fmt.Errorf("grant %+v on website kept", g)
				}
			}
			_, err := f.service.Create(ctx, f.olivia, f.acme.ID, repos.Input{Slug: "website", Name: "Website"})
			return got(err)
		}, wantEvents: []string{"repo.created"}},
		{name: "a Developer lacks repo.manage", run: func(ctx context.Context, f *fixture) error {
			return got(f.service.Delete(ctx, f.max, f.website.ID))
		}, wantErr: auth.ErrForbidden},
		{name: "a repository the viewer doesn't read", run: func(ctx context.Context, f *fixture) error {
			return got(f.service.Delete(ctx, f.max, f.secret.ID))
		}, wantErr: repos.ErrNotFound},
		{name: "one already deleted", run: func(ctx context.Context, f *fixture) error {
			if err := f.service.Delete(ctx, f.olivia, f.website.ID); err != nil {
				return got(err)
			}
			return got(f.service.Delete(ctx, f.olivia, f.website.ID))
		}, wantErr: repos.ErrNotFound},
		{name: "environments of its hold Terraform roots", run: func(ctx context.Context, f *fixture) error {
			f.store.TerraformEnvironments[f.website.ID] = 1
			return got(f.service.Delete(ctx, f.olivia, f.website.ID))
		}, wantErr: repos.ErrTerraformEnvironments},
	})
}

func TestPurge(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	if err := f.service.Delete(ctx, f.olivia, f.website.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := f.service.Purge(ctx); n != 0 || err != nil {
		t.Errorf("Purge() at once = %d, %v, want none: it waits for its teardowns", n, err)
	}
	f.service.SetClock(func() time.Time { return now.Add(repos.PurgeWait + time.Second) })
	if n, err := f.service.Purge(ctx); n != 1 || err != nil {
		t.Errorf("Purge() past the wait = %d, %v, want website", n, err)
	}
	if n, err := f.service.Purge(ctx); n != 0 || err != nil {
		t.Errorf("Purge() again = %d, %v, want none", n, err)
	}
}
