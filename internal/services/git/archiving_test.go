package git_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
)

// dueStore is git.ArchiveStore in memory: it answers what its fields say and keeps what it was asked.
type dueStore struct {
	due    []git.DueBranch
	merged []git.DueBranch
	err    error
	// perRepository is what DueBranches was asked for, and askedPushes the pushes MergedDue was asked of.
	perRepository int
	askedPushes   []uuid.UUID
}

func (s *dueStore) DueBranches(_ context.Context, _ time.Time, perRepository int) ([]git.DueBranch, error) {
	s.perRepository = perRepository
	return s.due, s.err
}

func (s *dueStore) MergedDue(_ context.Context, pushID uuid.UUID, _ time.Time) ([]git.DueBranch, error) {
	s.askedPushes = append(s.askedPushes, pushID)
	return s.merged, s.err
}

// branchStore is git.Store in memory that answers each push with the error its branch has, and keeps the pushes it
// recorded.
type branchStore struct {
	store
	errs map[string]error
}

func (s *branchStore) Record(_ context.Context, push git.Push) error {
	for _, u := range push.Updates {
		if err := s.errs[u.Name]; err != nil {
			return err
		}
	}
	s.recorded = append(s.recorded, push)
	return nil
}

func TestServiceArchive(t *testing.T) {
	repoID := uuid.New()
	merged := git.DueBranch{RepoID: repoID, Branch: "add-sso", Head: a, Cause: git.ArchiveMerged}
	idle := git.DueBranch{RepoID: repoID, Branch: "spike", Head: b, Cause: git.ArchiveInactive}
	broken := errors.New("the database is down")
	tests := []struct {
		name         string
		due          []git.DueBranch
		dueErr       error
		errs         map[string]error
		wantArchived []git.DueBranch
		wantResult   git.ArchiveResult
		wantErr      string
	}{
		{name: "every branch due", due: []git.DueBranch{merged, idle}, wantArchived: []git.DueBranch{merged, idle},
			wantResult: git.ArchiveResult{ArchivedCount: 2}},
		{name: "none due"},
		{name: "a branch that moved meanwhile is left as it is", due: []git.DueBranch{merged, idle},
			errs: map[string]error{"refs/heads/add-sso": &git.StaleError{Ref: "refs/heads/add-sso"}}, wantArchived: []git.DueBranch{idle},
			wantResult: git.ArchiveResult{ArchivedCount: 1, MovedCount: 1}},
		{name: "a repository gone meanwhile", due: []git.DueBranch{merged}, errs: map[string]error{"refs/heads/add-sso": git.ErrNotFound},
			wantResult: git.ArchiveResult{MovedCount: 1}},
		{name: "a refusal fails the run past the others", due: []git.DueBranch{merged, idle},
			errs: map[string]error{"refs/heads/add-sso": &git.RefusedError{Message: "add-sso needs repo.bypass"}}, wantArchived: []git.DueBranch{idle},
			wantResult: git.ArchiveResult{ArchivedCount: 1}, wantErr: "archiving branch add-sso of repository " + repoID.String() + ": refused: add-sso needs repo.bypass"},
		{name: "a store that fails to find them", dueErr: broken, wantErr: "the database is down"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &branchStore{errs: tt.errs}
			due := &dueStore{due: tt.due, err: tt.dueErr}
			result, err := git.NewService(s).WithArchiving(due).Archive(t.Context())
			if (tt.wantErr == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Archive() = %v, want %q", err, tt.wantErr)
			}
			if result != tt.wantResult {
				t.Errorf("Archive() = %+v, want %+v", result, tt.wantResult)
			}
			if due.perRepository != git.ArchivePerRun {
				t.Errorf("Archive() asked for %d branches a repository, want %d", due.perRepository, git.ArchivePerRun)
			}
			checkArchivePushes(t, s.recorded, tt.wantArchived)
		})
	}
}

// checkArchivePushes checks that pushes are Cobranch's archivings of want, in order: one ref each, from the head found
// to nothing, over transport api, with its cause.
func checkArchivePushes(t *testing.T, pushes []git.Push, want []git.DueBranch) {
	t.Helper()
	if len(pushes) != len(want) {
		t.Fatalf("recorded %d pushes, want %d: %+v", len(pushes), len(want), pushes)
	}
	seen := map[uuid.UUID]bool{}
	for i, p := range pushes {
		w := want[i]
		wantUpdates := []git.RefUpdate{{Name: "refs/heads/" + w.Branch, Old: w.Head, New: git.ZeroSHA}}
		if p.RepoID != w.RepoID || p.PusherID != auth.CobranchID || p.Transport != git.TransportAPI || p.ArchiveCause != w.Cause ||
			!reflect.DeepEqual(p.Updates, wantUpdates) || p.Pack != nil || p.Bypass || p.ID == uuid.Nil || seen[p.ID] {
			t.Errorf("push %d = %+v, want Cobranch's archiving of %+v", i, p, w)
		}
		seen[p.ID] = true
	}
}

func TestServiceArchiveWithoutStore(t *testing.T) {
	if _, err := git.NewService(&store{}).Archive(t.Context()); err == nil {
		t.Error("Archive() without an ArchiveStore = nil, want an error")
	}
}

func TestServiceProcessArchivesWhatItMerged(t *testing.T) {
	pushID := uuid.New()
	merged := git.DueBranch{RepoID: uuid.New(), Branch: "add-sso", Head: a, Cause: git.ArchiveMerged}
	broken := errors.New("the database is down")
	tests := []struct {
		name          string
		processed     uuid.UUID
		merged        []git.DueBranch
		dueErr        error
		wantAsked     []uuid.UUID
		wantArchived  []git.DueBranch
		wantProcessed bool
		wantErr       error
	}{
		{name: "a push that merged a branch due at once", processed: pushID, merged: []git.DueBranch{merged}, wantAsked: []uuid.UUID{pushID},
			wantArchived: []git.DueBranch{merged}, wantProcessed: true},
		{name: "a push that merged none due", processed: pushID, wantAsked: []uuid.UUID{pushID}, wantProcessed: true},
		{name: "no push waits", wantProcessed: false},
		{name: "a store that fails to find them leaves the push processed", processed: pushID, dueErr: broken, wantAsked: []uuid.UUID{pushID},
			wantProcessed: true, wantErr: broken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &branchStore{store: store{processed: tt.processed}}
			due := &dueStore{merged: tt.merged, err: tt.dueErr}
			processed, err := git.NewService(s).WithArchiving(due).Process(t.Context())
			if processed != tt.wantProcessed || !errors.Is(err, tt.wantErr) {
				t.Errorf("Process() = %v, %v, want %v, %v", processed, err, tt.wantProcessed, tt.wantErr)
			}
			if !reflect.DeepEqual(due.askedPushes, tt.wantAsked) {
				t.Errorf("Process() asked MergedDue of %v, want %v", due.askedPushes, tt.wantAsked)
			}
			checkArchivePushes(t, s.recorded, tt.wantArchived)
		})
	}
}
