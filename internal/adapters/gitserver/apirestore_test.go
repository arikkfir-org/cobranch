package gitserver_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/gitinternal"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// apiRestoreCase sets up main and branch feature a commit ahead of it, perhaps named by main's /cobranch.yaml, and
// archives feature for Olivia; perhaps then restores it once as feature again (twice), or pushes another branch named
// feature (taken). It then asks the Git server, on a token of Olivia's that holds perms (repo.read and repo.push, and
// repo.bypass when bypass, if none) or on none when anonymous, to restore the archived feature under as, for Olivia or
// for someone else, past its requirements when bypass, while another push moves main before each of the restoring's
// first mainMoves records, or creates a branch named as before its first when takenMeanwhile. It expects the
// restoring refused with wantErr, or feature back as as, the same branch, restored by Olivia.
type apiRestoreCase struct {
	name           string
	as             string
	settings       string
	twice          bool
	taken          bool
	bypass         bool
	perms          []string
	anonymous      bool
	someoneElse    bool
	mainMoves      int
	takenMeanwhile bool
	wantErr        error
}

func apiRestoreCases() []apiRestoreCase {
	return []apiRestoreCase{
		{name: "under the name it was archived with", as: "feature"},
		{name: "under another name", as: "feature-again"},
		{name: "a name a live branch has", as: "feature", taken: true, wantErr: &code.RestoreError{Code: code.RestoreNameTaken}},
		{name: "a branch restored already", as: "feature-again", twice: true, wantErr: &code.RestoreError{Code: code.RestoreRefused}},
		{name: "while another push moves main", as: "feature", mainMoves: 1},
		{name: "while other pushes keep moving main", as: "feature", mainMoves: 3, wantErr: &code.RestoreError{Code: code.RestoreRefused}},
		{name: "a name another push takes meanwhile", as: "feature", takenMeanwhile: true, wantErr: &code.RestoreError{Code: code.RestoreNameTaken}},
		{name: "a name /cobranch.yaml names, past its requirements", as: "feature", settings: requireFeature, bypass: true},
		{name: "a name /cobranch.yaml names, without bypassing them", as: "feature", settings: requireFeature,
			perms: []string{"repo.read", "repo.push", "repo.bypass"}, wantErr: &code.RestoreError{Code: code.RestoreRefused}},
		{name: "past its requirements without repo.bypass", as: "feature", settings: requireFeature, bypass: true,
			perms: []string{"repo.read", "repo.push"}, wantErr: auth.ErrForbidden},
		{name: "a viewer without repo.push", as: "feature", perms: []string{"repo.read", "repo.merge"}, wantErr: auth.ErrForbidden},
		{name: "a restoring for someone besides the viewer", as: "feature", someoneElse: true, wantErr: auth.ErrForbidden},
		{name: "no viewer finds no repository", as: "feature", anonymous: true, wantErr: repos.ErrNotFound},
	}
}

func TestRestoreBranchByAPI(t *testing.T) {
	t.Parallel()
	for _, tt := range apiRestoreCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, client, id, feature := apiRestoreRepo(t, tt)
			by := olivia
			if tt.someoneElse {
				by = uuid.New()
			}
			asker := apiDeleteCase{anonymous: tt.anonymous, perms: tt.perms, bypass: tt.bypass}.asker(t, s)
			err := client.RestoreBranch(asker, website, code.RestoreRequest{ID: id, Branch: tt.as, Head: feature, By: by, Bypass: tt.bypass})
			if !sameRestoreRefusal(err, tt.wantErr) {
				t.Fatalf("RestoreBranch = %v, want %v", err, tt.wantErr)
			}
			archived := query[int](t, s.pool, "SELECT count(*) FROM branches WHERE id = $1 AND archived_at IS NOT NULL", id)
			if tt.wantErr != nil {
				if archived != 1 && !tt.twice {
					t.Errorf("feature is no longer archived")
				}
				return
			}
			checkRestored(t, s, tt, id, feature)
		})
	}
}

// apiRestoreRepo sets up tt's repository with feature archived, and returns the stack, a client of a Git server's
// internal call over it, the archived branch's ID and its head.
func apiRestoreRepo(t *testing.T, tt apiRestoreCase) (*stack, *gitinternal.Client, uuid.UUID, string) {
	t.Helper()
	s, client, feature := apiDeleteRepo(t, apiDeleteCase{settings: tt.settings})
	archiver := auth.WithToken(t.Context(), s.token(olivia, "repo.read", "repo.push", "repo.bypass"))
	if err := client.ArchiveBranch(archiver, website, code.ArchiveRequest{Branch: "feature", Head: feature, By: olivia, Bypass: tt.settings != ""}); err != nil {
		t.Fatalf("archiving feature: %v", err)
	}
	s.process()
	id := query[uuid.UUID](t, s.pool, "SELECT id FROM branches WHERE repo_id = $1 AND name = 'feature' AND archived_at IS NOT NULL", website)
	switch {
	case tt.twice:
		if err := client.RestoreBranch(archiver, website, code.RestoreRequest{ID: id, Branch: "feature", Head: feature, By: olivia}); err != nil {
			t.Fatalf("restoring feature first: %v", err)
		}
	case tt.taken:
		dir := clone(t, s.bypassURL())
		mustGit(t, dir, "checkout", "-q", "-b", "feature", "main")
		commit(t, dir, "other.txt", "another feature\n")
		mustGit(t, dir, "push", "-q", "origin", "feature")
	}
	s.process()
	s.record = racing(t, s, tt)
	return s, client, id, feature
}

// racing is the record hook that has another push run ahead of the restoring's records, as one that commits between
// the restoring's snapshot and its record would: a push of a new commit to main before each of the first
// tt.mainMoves, and one that creates a branch named tt.as before the first when tt.takenMeanwhile; nil for none.
func racing(t *testing.T, s *stack, tt apiRestoreCase) func(ctx context.Context, push git.Push, next git.Store) error {
	t.Helper()
	if tt.mainMoves == 0 && !tt.takenMeanwhile {
		return nil
	}
	other := clone(t, s.bypassURL())
	mustGit(t, other, "checkout", "-q", "main")
	var refspecs []string
	if tt.takenMeanwhile {
		refspecs = append(refspecs, "main:refs/heads/"+tt.as)
	}
	for i := range tt.mainMoves {
		refspecs = append(refspecs, commit(t, other, "moved.txt", fmt.Sprintf("main moved %d\n", i))+":refs/heads/main")
	}
	var restorings atomic.Int32
	return func(ctx context.Context, push git.Push, next git.Store) error {
		if push.RestoredBranchID == uuid.Nil {
			return next.Record(ctx, push)
		}
		if n := int(restorings.Add(1)); n <= len(refspecs) {
			if out, err := gitCmd(t, other, "push", "-q", "origin", refspecs[n-1]); err != nil {
				return fmt.Errorf("pushing %s first: %w\n%s", refspecs[n-1], err, out)
			}
		}
		return next.Record(ctx, push)
	}
}

// checkRestored checks that the archived branch of id lives again as tt.as at feature, its ref back, through a push
// over transport api that Olivia made and event branch.restored names, with its status worked out again once the push
// worker processed the push, and that a bypass of its requirements was recorded.
func checkRestored(t *testing.T, s *stack, tt apiRestoreCase, id uuid.UUID, feature string) {
	t.Helper()
	if got := query[string](t, s.pool, "SELECT sha FROM refs WHERE repo_id = $1 AND name = $2", website, "refs/heads/"+tt.as); got != feature {
		t.Errorf("%s's ref is at %s, want %s", tt.as, got, feature)
	}
	restorings := query[int](t, s.pool, `SELECT count(*) FROM pushes p JOIN events e ON e.kind = 'branch.restored' AND (e.details ->> 'push')::uuid = p.id
		WHERE p.repo_id = $1 AND p.transport = 'api' AND p.pusher_id = $2 AND e.actor_id = $2 AND e.details ->> 'branchID' = $3`, website, olivia, id.String())
	if restorings != 1 {
		t.Errorf("%d pushes over api restored feature for Olivia, want 1", restorings)
	}
	s.process()
	live := query[int](t, s.pool, `SELECT count(*) FROM branches WHERE id = $1 AND name = $2 AND head = $3 AND archived_at IS NULL
		AND status IS NOT NULL AND status <> 'processing'`, id, tt.as, feature)
	if live != 1 {
		t.Errorf("the archived branch doesn't live again as %s at %s with a status", tt.as, feature)
	}
	bypassed := query[int](t, s.pool, "SELECT count(*) FROM events WHERE kind = 'branch.bypassed' AND subject_id = $1 AND details->>'branch' <> 'main'", website)
	if want := map[bool]int{true: 2, false: 0}[tt.settings != ""]; bypassed != want {
		t.Errorf("%d bypasses recorded, want %d: the archiving's and the restoring's", bypassed, want)
	}
}

// sameRestoreRefusal reports whether err is want: a *code.RestoreError of the same code, or the same error.
func sameRestoreRefusal(err, want error) bool {
	var wantRefused, gotRefused *code.RestoreError
	switch {
	case want == nil || err == nil:
		return err == nil && want == nil
	case errors.As(want, &wantRefused):
		return errors.As(err, &gotRefused) && gotRefused.Code == wantRefused.Code
	}
	return errors.Is(err, want)
}
