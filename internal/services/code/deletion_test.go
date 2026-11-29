package code_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

func TestDeleteArchivedBranch(t *testing.T) {
	mo := func(f *archivedFixture) code.Viewer { return f.mo }
	tests := []struct {
		name    string
		viewer  func(f *archivedFixture) code.Viewer
		id      func(f *archivedFixture) uuid.UUID
		head    string
		atWork  []int64
		wantErr error
	}{
		{name: "a Maintainer deletes one at the head they saw", viewer: mo, head: sha(1)},
		{name: "or at whatever head it has", viewer: mo},
		{name: "a merged one too", viewer: mo, id: func(f *archivedFixture) uuid.UUID { return f.two.ID }, head: sha(2)},
		{name: "at another head it is refused", viewer: mo, head: sha(2), wantErr: code.ErrBranchMoved},
		{name: "a head that is no commit's name", viewer: mo, head: "main", wantErr: &orgs.ValidationError{Code: "head.invalid"}},
		{name: "while agent tasks work on it", viewer: mo, atWork: []int64{12, 14},
			wantErr: &code.TasksAtWorkError{Branch: "fix/one", Numbers: []int64{12, 14}}},
		{name: "while one agent task works on it", viewer: mo, atWork: []int64{3},
			wantErr: &code.TasksAtWorkError{Branch: "fix/one", Numbers: []int64{3}}},
		{name: "a Developer, who archives and restores, may not", viewer: func(f *archivedFixture) code.Viewer { return f.dana },
			wantErr: auth.ErrForbidden},
		{name: "a Reader may not", viewer: func(f *archivedFixture) code.Viewer { return f.max }, wantErr: auth.ErrForbidden},
		{name: "a live branch's ID", viewer: mo, id: func(f *archivedFixture) uuid.UUID { return codetest.BranchID(f.repo, "feature/x") },
			wantErr: repos.ErrNotFound},
		{name: "an ID no branch has", viewer: mo, id: func(*archivedFixture) uuid.UUID { return uuid.New() }, wantErr: repos.ErrNotFound},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *archivedFixture) code.Viewer { return f.nia },
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			id := f.one.ID
			if tt.id != nil {
				id = tt.id(f)
			}
			f.store.AtWork[id] = tt.atWork
			err := f.service.DeleteArchivedBranch(t.Context(), tt.viewer(f), f.repo, id, tt.head)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("DeleteArchivedBranch = %v, want %v", err, tt.wantErr)
			}
			_, readErr := f.service.ArchivedBranch(t.Context(), f.mo, f.repo, id)
			deletedBy, deleted := f.store.Deleted[id]
			switch {
			case tt.wantErr == nil && (!deleted || deletedBy != f.mo.ID || !errors.Is(readErr, repos.ErrNotFound)):
				t.Errorf("after the deletion, deleted by %v (%t), read %v; want gone, deleted by Mo", deletedBy, deleted, readErr)
			case tt.wantErr != nil && deleted:
				t.Errorf("a refused deletion deleted the branch")
			}
		})
	}
}

// TestTasksAtWorkError checks what a deletion that tasks at work hold back says, for one task and for several.
func TestTasksAtWorkError(t *testing.T) {
	tests := []struct {
		numbers []int64
		want    string
	}{
		{numbers: []int64{3}, want: "Agent task #3 still works on fix/one: delete it once the task ends."},
		{numbers: []int64{12, 14}, want: "Agent tasks #12 and #14 still work on fix/one: delete it once they end."},
		{numbers: []int64{2, 7, 9}, want: "Agent tasks #2, #7 and #9 still work on fix/one: delete it once they end."},
	}
	for _, tt := range tests {
		if got := (&code.TasksAtWorkError{Branch: "fix/one", Numbers: tt.numbers}).Error(); got != tt.want {
			t.Errorf("TasksAtWorkError(%v) = %q, want %q", tt.numbers, got, tt.want)
		}
	}
}
