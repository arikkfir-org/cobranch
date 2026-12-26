package repos_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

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

// issueDeletion is a repos.Issues that keeps whose issues it was asked to delete, and by whom, and answers err.
type issueDeletion struct {
	orgID, repoID, viewerID uuid.UUID
	err                     error
}

func (d *issueDeletion) DeleteOfRepository(_ context.Context, v repos.Viewer, orgID, repoID uuid.UUID) error {
	d.orgID, d.repoID, d.viewerID = orgID, repoID, v.ID
	return d.err
}

// TestDeleteWithIssues checks that deleting a repository deletes its issues for the same viewer, that it fails when they
// can't be deleted, and that it asks for none when the viewer may not delete the repository.
func TestDeleteWithIssues(t *testing.T) {
	t.Parallel()
	errLocked := errors.New("locked")
	for _, tc := range []struct {
		name      string
		viewer    func(f *fixture) repos.Viewer
		issuesErr error
		want      error
		asked     bool
	}{
		{"with its issues", func(f *fixture) repos.Viewer { return f.olivia }, nil, nil, true},
		{"its issues fail to go", func(f *fixture) repos.Viewer { return f.olivia }, errLocked, errLocked, true},
		{"a Developer lacks repo.manage", func(f *fixture) repos.Viewer { return f.max }, nil, auth.ErrForbidden, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			deletion := &issueDeletion{err: tc.issuesErr}
			f.service.WithIssues(deletion)
			if err := f.service.Delete(t.Context(), tc.viewer(f), f.website.ID); !errors.Is(err, tc.want) {
				t.Fatalf("Delete() = %v, want %v", err, tc.want)
			}
			want := issueDeletion{err: tc.issuesErr}
			if tc.asked {
				want.orgID, want.repoID, want.viewerID = f.acme.ID, f.website.ID, tc.viewer(f).ID
			}
			if *deletion != want {
				t.Errorf("asked to delete the issues of %+v, want %+v", *deletion, want)
			}
		})
	}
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
