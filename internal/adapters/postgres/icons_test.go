package postgres

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// TestCodeStoreIcons works out website's icon: due while its main moved past the commit its icon was found at, or
// none was, and shown in its summary while it has one. Secret has no main, so it is never due. Each step builds on the
// one before, so they run in order.
func TestCodeStoreIcons(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx := context.Background()
	r := NewRepoStore(f.pool)
	due := func(t *testing.T, want []code.IconDue) {
		t.Helper()
		got, err := f.c.IconsDue(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("IconsDue() = %+v, want %+v", got, want)
		}
	}
	icon := func(t *testing.T, wantPath, wantCommit string) {
		t.Helper()
		got, err := r.Summaries(ctx, f.acme.ID, []uuid.UUID{f.website.ID, f.secret.ID})
		if err != nil {
			t.Fatal(err)
		}
		if s := got[f.website.ID]; s.IconPath != wantPath || s.IconCommit != wantCommit {
			t.Errorf("website's icon = %q at %q, want %q at %q", s.IconPath, s.IconCommit, wantPath, wantCommit)
		}
		if s := got[f.secret.ID]; s.IconPath != "" || s.IconCommit != "" {
			t.Errorf("secret's icon = %q at %q, want none", s.IconPath, s.IconCommit)
		}
	}
	website := code.IconDue{OrgID: f.acme.ID, RepoID: f.website.ID, Head: f.shaD}

	t.Run("due before it was ever worked out", func(t *testing.T) {
		due(t, []code.IconDue{website})
		icon(t, "", "")
	})
	t.Run("found at main's head", func(t *testing.T) {
		if err := f.c.SetIcon(ctx, f.acme.ID, f.website.ID, f.shaD, "docs/logo.png"); err != nil {
			t.Fatal(err)
		}
		due(t, nil)
		icon(t, "docs/logo.png", f.shaD)
	})
	t.Run("due again once main moves, keeping the icon until then", func(t *testing.T) {
		exec(ctx, t, f.pool, "UPDATE refs SET sha = $2 WHERE repo_id = $1 AND name = 'refs/heads/main'", f.website.ID, shaC)
		due(t, []code.IconDue{{OrgID: f.acme.ID, RepoID: f.website.ID, Head: shaC}})
		icon(t, "docs/logo.png", f.shaD)
	})
	t.Run("none at the new head", func(t *testing.T) {
		if err := f.c.SetIcon(ctx, f.acme.ID, f.website.ID, shaC, ""); err != nil {
			t.Fatal(err)
		}
		due(t, nil)
		icon(t, "", "")
	})
	t.Run("at most the limit", func(t *testing.T) {
		exec(ctx, t, f.pool, "DELETE FROM repository_icons")
		got, err := f.c.IconsDue(ctx, 0)
		if err != nil || len(got) != 0 {
			t.Errorf("IconsDue(0) = %+v, %v; want none", got, err)
		}
	})
}
