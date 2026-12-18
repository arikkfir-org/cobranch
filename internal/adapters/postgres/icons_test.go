package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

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

// TestRepositoryIconsNotify checks which changes of website's icon wake the watchers of Acme's lists: every change of
// what its summary shows, and not a later commit that still shows no icon. Each step builds on the one before, so
// they run in order.
func TestRepositoryIconsNotify(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := ListenChanges(ctx, f.pool)
	acme, stop := hub.Watch(f.acme.ID)
	defer stop()
	select {
	case <-acme: // every watcher wakes once the hub starts to listen
	case <-time.After(10 * time.Second):
		t.Fatal("no wake once the hub listened")
	}
	steps := []struct {
		name     string
		sql      string
		args     []any
		wantWake bool
	}{
		{name: "an icon found", sql: "INSERT INTO repository_icons (repo_id, org_id, sha, path) VALUES ($1, $2, $3, 'logo.png')",
			args: []any{f.website.ID, f.acme.ID, f.shaD}, wantWake: true},
		{name: "the same icon at a later commit", sql: "UPDATE repository_icons SET sha = $2 WHERE repo_id = $1",
			args: []any{f.website.ID, shaC}, wantWake: true},
		{name: "no icon any more", sql: "UPDATE repository_icons SET sha = $2, path = '' WHERE repo_id = $1",
			args: []any{f.website.ID, f.shaD}, wantWake: true},
		{name: "still none at a later commit", sql: "UPDATE repository_icons SET sha = $2 WHERE repo_id = $1",
			args: []any{f.website.ID, shaC}},
		{name: "the row gone", sql: "DELETE FROM repository_icons WHERE repo_id = $1", args: []any{f.website.ID}, wantWake: true},
	}
	for _, step := range steps {
		exec(ctx, t, f.pool, step.sql, step.args...)
		select {
		case <-acme:
			if !step.wantWake {
				t.Errorf("%s woke Acme's watcher", step.name)
			}
		case <-time.After(500 * time.Millisecond):
			if step.wantWake {
				t.Errorf("%s didn't wake Acme's watcher", step.name)
			}
		}
	}
}
