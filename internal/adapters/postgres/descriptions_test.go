package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/repos"
)

func TestCodeStoreDescribeBranch(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx := context.Background()
	// The cases run in order: each starts from the description the one before left.
	tests := []struct {
		name     string
		branch   string
		version  int64
		markdown string
		want     code.BranchDescription
		wantHead string
		wantErr  error
	}{
		{name: "a branch never described", branch: "feature", markdown: "Adds c.", want: code.BranchDescription{Markdown: "Adds c.", Version: 1}, wantHead: shaC},
		{name: "a change from the version read", branch: "feature", version: 1, markdown: "Adds *c*.", want: code.BranchDescription{Markdown: "Adds *c*.", Version: 2},
			wantHead: shaC},
		{name: "a change from a version since replaced", branch: "feature", version: 1, markdown: "Adds d.", wantErr: code.ErrDescriptionChanged},
		{name: "a change from whatever it is", branch: "feature", version: code.AnyDescription, markdown: "", want: code.BranchDescription{Version: 3}, wantHead: shaC},
		{name: "a branch a push deleted", branch: "old", version: code.AnyDescription, markdown: "Old.", wantErr: repos.ErrNotFound},
		{name: "a name no branch has", branch: "nothing", markdown: "None.", wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, head, err := f.c.DescribeBranch(ctx, f.olivia, f.website.ID, tt.branch, tt.version, tt.markdown)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if err == nil && (got != tt.want || head != tt.wantHead) {
				t.Errorf("got %+v at %s, want %+v at %s", got, head, tt.want, tt.wantHead)
			}
		})
	}
	got, head, err := f.c.BranchDescription(ctx, f.website.ID, "feature")
	if err != nil || got != (code.BranchDescription{Version: 3}) || head != shaC {
		t.Errorf("BranchDescription(feature) = %+v at %s, %v", got, head, err)
	}
	// Each change that changed it is audited, naming who made it.
	var changes []string
	for _, row := range auditLog(t, f.pool, "branches") {
		if d, ok := row.After["description"].(string); ok && row.Principal != nil && *row.Principal == f.olivia {
			changes = append(changes, d)
		}
	}
	if want := []string{"Adds c.", "Adds *c*.", ""}; len(changes) != len(want) || changes[0] != want[0] || changes[1] != want[1] || changes[2] != want[2] {
		t.Errorf("audited %q, want %q", changes, want)
	}
}

func TestCodeStoreArchivedBranchDescription(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx := context.Background()
	old, err := f.c.ArchivedBranchNamed(ctx, f.website.ID, "old")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE branches SET description = 'Was old.', description_version = 4 WHERE id = $1", old.ID); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		id       uuid.UUID
		want     code.BranchDescription
		wantHead string
		wantErr  error
	}{
		{name: "an archived branch's, with the head it was archived at", id: old.ID, want: code.BranchDescription{Markdown: "Was old.", Version: 4}, wantHead: shaA},
		{name: "a live branch's ID", id: f.liveBranchID(t, "feature"), wantErr: repos.ErrNotFound},
		{name: "an ID no branch has", id: uuid.New(), wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, head, err := f.c.ArchivedBranchDescription(ctx, f.website.ID, tt.id)
			if !errors.Is(err, tt.wantErr) || err == nil && (got != tt.want || head != tt.wantHead) {
				t.Errorf("got %+v at %s, %v, want %+v at %s, %v", got, head, err, tt.want, tt.wantHead, tt.wantErr)
			}
		})
	}
}

// TestReaderMigrationsMarkChecksStale checks that migrating up a migration that has checks read more records every scope
// with a check as changed after it: a check from before didn't read it, so servers of either version find it stale.
func TestReaderMigrationsMarkChecksStale(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		migration int64
	}{
		{name: "branches' descriptions", migration: 110},
		{name: "files", migration: 182},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPublicationFixture(t)
			ctx := context.Background()
			c := f.start(t)
			f.finish(t, f.claim(t, c.ID))
			schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
			if _, err := schema.provider.DownTo(ctx, tc.migration-1); err != nil {
				t.Fatalf("rolling %d back = %v", tc.migration, err)
			}
			if _, err := schema.provider.UpTo(ctx, tc.migration); err != nil {
				t.Fatalf("migrating %d up again = %v", tc.migration, err)
			}
			if n := count(t, f.pool, `SELECT count(*) FROM publication_changes ch JOIN publication_checks c ON ch.org_id = c.org_id
				AND ch.repo_id IS NOT DISTINCT FROM c.repo_id WHERE c.id = $1 AND ch.changed_at > c.finished_at`, c.ID); n != 1 {
				t.Errorf("after migrating up again, %d changes to the check's repository after it, want 1", n)
			}
		})
	}
}
