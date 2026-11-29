package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// archivedFeature records website's main at a and feature at b, then a push that removes feature's ref, which
// archives it, and answers the archived branch's ID.
func (f *gitFixture) archivedFeature(t *testing.T) uuid.UUID {
	t.Helper()
	steps := []git.Push{
		pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
			commit(shaA, person("Olivia", "olivia@example.com"))),
		pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaB}},
			commit(shaB, person("Olivia", "olivia@example.com"), shaA)),
		pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaB, New: git.ZeroSHA}}),
	}
	for i, p := range steps {
		if err := f.g.Record(context.Background(), p); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	f.process(t)
	var id uuid.UUID
	if err := f.pool.QueryRow(context.Background(), "SELECT id FROM branches WHERE repo_id = $1 AND name = 'feature' AND archived_at IS NOT NULL",
		f.website.ID).Scan(&id); err != nil {
		t.Fatalf("reading archived feature: %v", err)
	}
	return id
}

// TestGitStoreRestoresArchivedBranch checks that a push restoring an archived branch, which creates a branch's ref at
// the head it was archived at, brings the same row back to life under the name the ref gives, with nothing of its
// archiving, and that events branch.restored and repo.pushed name it; and that a push restoring a branch that isn't
// archived at that head is refused, changing nothing.
func TestGitStoreRestoresArchivedBranch(t *testing.T) {
	t.Parallel()
	tests := []storeRestoreCase{
		{name: "under the name it was archived with", as: "feature", head: shaB},
		{name: "under another name", as: "feature-again", head: shaB},
		{name: "at a head it wasn't archived at", as: "feature", head: shaA, wantErr: true},
		{name: "a branch restored already", as: "feature-again", head: shaB, twice: true, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t)
		})
	}
}

// storeRestoreCase archives website's feature, perhaps restores it once as feature (twice), and records a push that
// restores it as as at head; it expects the push refused, or the branch back.
type storeRestoreCase struct {
	name    string
	as      string
	head    string
	twice   bool
	wantErr bool
}

func (tt storeRestoreCase) run(t *testing.T) {
	f := newGitFixture(t)
	id := f.archivedFeature(t)
	restore := func(name string) error {
		p := pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/" + name, Old: git.ZeroSHA, New: tt.head}})
		p.Transport, p.RestoredBranchID = git.TransportAPI, id
		return f.g.Record(context.Background(), p)
	}
	if tt.twice {
		if err := restore("feature"); err != nil {
			t.Fatalf("the first restoring: %v", err)
		}
	}
	err := restore(tt.as)
	var refused *git.RefusedError
	switch {
	case tt.wantErr && !errors.As(err, &refused):
		t.Fatalf("Record() = %v, want the push refused", err)
	case tt.wantErr:
		if got := count(t, f.pool, "SELECT count(*) FROM refs WHERE repo_id = $1 AND name = $2", f.website.ID, "refs/heads/"+tt.as); got != 0 {
			t.Errorf("the refused push created %s's ref", tt.as)
		}
	case err != nil:
		t.Fatalf("Record() = %v", err)
	default:
		checkRestored(t, f, id, tt.as)
	}
}

// checkRestored checks that the branch of id lives again as name at b, with nothing of its archiving and its status
// to be worked out, alone of website's branches of that name; that events branch.restored and repo.pushed name it; and
// that the activity's push names it.
func checkRestored(t *testing.T, f *gitFixture, id uuid.UUID, name string) {
	t.Helper()
	ctx := context.Background()
	live := "SELECT count(*) FROM branches WHERE id = $1 AND name = $2 AND head = $3 AND archived_at IS NULL AND archived_by IS NULL " +
		"AND archive_cause IS NULL AND archived_base IS NULL"
	for query, args := range map[string][]any{
		live: {id, name, shaB},
		"SELECT count(*) FROM branches WHERE repo_id = $1 AND name = $2":                           {f.website.ID, name},
		"SELECT count(*) FROM refs WHERE repo_id = $1 AND name = 'refs/heads/' || $2 AND sha = $3": {f.website.ID, name, shaB},
		"SELECT count(*) FROM events WHERE kind = 'branch.restored' AND subject_id = $1 AND details ->> 'branchID' = $2 AND details ->> 'branch' = $3 " +
			"AND details ->> 'archivedName' = 'feature' AND details ->> 'head' = $4": {f.website.ID, id.String(), name, shaB},
		"SELECT count(*) FROM events WHERE kind = 'repo.pushed' AND subject_id = $1 AND details ->> 'restoredBranchID' = $2": {f.website.ID, id.String()},
	} {
		if got := count(t, f.pool, query, args...); got != 1 {
			t.Errorf("%s %v = %d, want 1", query, args, got)
		}
	}
	f.process(t)
	c := NewCodeStore(f.pool)
	activity, err := c.Activity(ctx, f.acme.ID, []uuid.UUID{f.website.ID}, code.ActivityCursor{}, 1)
	if err != nil || len(activity) != 1 || activity[0].Kind != code.ActivityPushed || activity[0].RestoredBranchID != id {
		t.Errorf("Activity() = %+v, %v, want the push that restored %s", activity, err, id)
	}
}
